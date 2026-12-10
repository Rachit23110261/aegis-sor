package benchmark

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"net"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Rachit23110261/aegis-sor.git/internal/agents"
	"github.com/Rachit23110261/aegis-sor.git/internal/gateway"
	"github.com/Rachit23110261/aegis-sor.git/internal/orderbook"
	"github.com/Rachit23110261/aegis-sor.git/internal/protocol"
	"github.com/Rachit23110261/aegis-sor.git/internal/router"
	"github.com/Rachit23110261/aegis-sor.git/internal/store"
)

const (
	EngineVersion             = "aegis-arena-v2.0"
	warmupTicksPerRegime      = uint64(150)
	minFillsPerRegime         = uint64(15)
	forcedLiquidationBps      = 15.0   // 15 bps impact haircut on residual inventory at regime end
	stepVolFloor              = 0.0004 // 4 bps per 10-tick step floor against Sharpe denominator gaming
	defaultAgentsPerCandidate = 25
	totalCandidateCohortCap   = 2_500_000.0 // Standardized ₹25,00,000 capital per competing submission
	maxTotalArenaUserAgents   = 3_200       // Leaves headroom below agents.MaxSocietyAgents (5,000)
)

var benchSessionSeq atomic.Uint64

func init() {
	benchSessionSeq.Store(uint64(time.Now().UnixNano()))
}

type RegimeSpec struct {
	ID       string
	Name     string
	Ticks    uint64
	P0Rupees float64
	VolScale float64
}

var OutOfSampleDailyRegimes = []RegimeSpec{
	{ID: "range", Name: "Mean-Reverting Range", Ticks: 1500, P0Rupees: 250.0, VolScale: 1.0},
	{ID: "breakout", Name: "Trend Breakout", Ticks: 1500, P0Rupees: 250.0, VolScale: 1.35},
	{ID: "shock", Name: "Volatility Liquidity Shock", Ticks: 1500, P0Rupees: 250.0, VolScale: 1.9},
}

type openPassiveOrder struct {
	orderID  uint64
	venueID  uint8
	brokerID uint32
	placedAt uint64
}

type candidateArenaState struct {
	sub             store.ActiveSubmissionRecord
	cohortName      string
	compiled        *agents.CompiledCustomStrategy
	brokers         []*agents.Broker
	initialCap      float64
	equityCurve     []float64
	disqualifiedErr error

	regimeResults  []store.RegimeResult
	allStepReturns []float64
	sumSharpe      float64
	sumSortino     float64
	sumReturn      float64
	worstDD        float64
	totalFills     uint64
	posSteps       int
	allSteps       int
}

func ComputeDailyMarketSeedHash(evalDate string) string {
	sum := sha256.Sum256([]byte("aegis-shared-arena:" + evalDate + ":" + EngineVersion))
	return hex.EncodeToString(sum[:16])
}

func deriveUint64Seed(material string) uint64 {
	sum := sha256.Sum256([]byte(material))
	return binary.BigEndian.Uint64(sum[:8])
}

// EvaluateFrozenSubmission evaluates a single submission (useful for local dry-runs).
func EvaluateFrozenSubmission(
	ctx context.Context,
	evalDate string,
	sub store.ActiveSubmissionRecord,
	venueAddrs map[uint8]string,
) (store.DailyEvaluationOutcome, error) {
	outcomes, disq, err := EvaluateArenaBatch(ctx, evalDate, []store.ActiveSubmissionRecord{sub}, venueAddrs)
	if err != nil {
		return store.DailyEvaluationOutcome{}, err
	}
	if dErr, failed := disq[sub.ID]; failed {
		return store.DailyEvaluationOutcome{}, dErr
	}
	if len(outcomes) == 0 {
		return store.DailyEvaluationOutcome{}, fmt.Errorf("no evaluation outcome produced for %s", sub.ID)
	}
	return outcomes[0], nil
}

// EvaluateArenaBatch spawns ALL active user submissions into the SAME shared order book
// alongside native background liquidity and flow cohorts so every strategy competes head-to-head
// across all 3 daily market regimes.
func EvaluateArenaBatch(
	ctx context.Context,
	evalDate string,
	activeSubs []store.ActiveSubmissionRecord,
	venueAddrs map[uint8]string,
) (outcomes []store.DailyEvaluationOutcome, disqualified map[string]error, err error) {
	disqualified = make(map[string]error)
	if len(activeSubs) == 0 {
		return nil, disqualified, nil
	}

	// Sort deterministically by Submission ID so agent/seed assignment never depends on DB row order
	sortedSubs := make([]store.ActiveSubmissionRecord, len(activeSubs))
	copy(sortedSubs, activeSubs)
	sort.Slice(sortedSubs, func(i, j int) bool {
		return sortedSubs[i].ID < sortedSubs[j].ID
	})

	// 1. Compile all candidate DSL snapshots upfront; isolate any broken snapshot immediately
	candidates := make([]*candidateArenaState, 0, len(sortedSubs))
	for _, sub := range sortedSubs {
		compiled, compErr := compileCandidateSubmission(sub)
		if compErr != nil {
			disqualified[sub.ID] = fmt.Errorf("compile snapshot %s: %w", safeShortHash(sub.SnapshotHash), compErr)
			continue
		}
		candidates = append(candidates, &candidateArenaState{
			sub:            sub,
			cohortName:     fmt.Sprintf("sub:%s", sub.ID),
			compiled:       compiled,
			allStepReturns: make([]float64, 0, 512),
		})
	}

	if len(candidates) == 0 {
		return nil, disqualified, nil
	}

	// 2. Run all 3 daily regimes with all valid candidates competing simultaneously in one shared book
	for _, regime := range OutOfSampleDailyRegimes {
		activeCandidates := make([]*candidateArenaState, 0, len(candidates))
		for _, c := range candidates {
			if c.disqualifiedErr == nil {
				activeCandidates = append(activeCandidates, c)
			}
		}
		if len(activeCandidates) == 0 {
			break
		}

		marketSeed := deriveUint64Seed(fmt.Sprintf("%s:shared-arena:%s", evalDate, regime.ID))
		if regErr := runSharedArenaRegime(ctx, evalDate, regime, marketSeed, activeCandidates, venueAddrs); regErr != nil {
			return nil, disqualified, fmt.Errorf("shared regime %s failed: %w", regime.ID, regErr)
		}
	}

	// 3. Aggregate cross-regime performance for surviving candidates
	numRegimes := float64(len(OutOfSampleDailyRegimes))
	totalBenchmarkTicks := 0
	for _, r := range OutOfSampleDailyRegimes {
		totalBenchmarkTicks += int(r.Ticks)
	}

	for _, c := range candidates {
		if c.disqualifiedErr != nil {
			disqualified[c.sub.ID] = c.disqualifiedErr
			continue
		}

		winRate := 0.0
		if c.allSteps > 0 {
			winRate = (float64(c.posSteps) / float64(c.allSteps)) * 100.0
		}

		outcomes = append(outcomes, store.DailyEvaluationOutcome{
			SubmissionID:    c.sub.ID,
			UserID:          c.sub.UserID,
			EvaluationDate:  evalDate,
			DailyReturnPct:  round4(c.sumReturn / numRegimes),
			DailySharpe:     round2(c.sumSharpe / numRegimes),
			DailySortino:    round2(c.sumSortino / numRegimes),
			DailyMaxDDPct:   round2(c.worstDD),
			DailyFills:      int64(c.totalFills),
			DailyWinRatePct: round2(winRate),
			BenchmarkTicks:  totalBenchmarkTicks,
			StepReturns:     c.allStepReturns,
			RegimeBreakdown: c.regimeResults,
		})
	}

	return outcomes, disqualified, nil
}

func compileCandidateSubmission(sub store.ActiveSubmissionRecord) (*agents.CompiledCustomStrategy, error) {
	bounds := make([]agents.DSLParamBound, len(sub.Snapshot.ParamSchema))
	for i, p := range sub.Snapshot.ParamSchema {
		bounds[i] = agents.DSLParamBound{
			Key:        p.Key,
			Label:      p.Label,
			Unit:       p.Unit,
			Kind:       p.Kind,
			Step:       p.Step,
			DefaultMin: p.DefaultMin,
			DefaultMax: p.DefaultMax,
			AbsMin:     p.AbsMin,
			AbsMax:     p.AbsMax,
		}
	}

	return agents.CompileCustomStrategy(agents.CustomStrategyDefinition{
		VersionID:           sub.SourceVersionID,
		StrategyID:          sub.SourceStrategyID,
		StrategyName:        sub.StrategyName,
		VersionNum:          sub.Snapshot.VersionNum,
		DSLSource:           sub.Snapshot.DSLSource,
		ParamSchema:         bounds,
		IsLiquidityProvider: sub.Snapshot.IsLiquidityProvider,
	})
}

func runSharedArenaRegime(
	ctx context.Context,
	evalDate string,
	regime RegimeSpec,
	marketSeed uint64,
	candidates []*candidateArenaState,
	venueAddrs map[uint8]string,
) error {
	sessionID := benchSessionSeq.Add(1)
	bBook := orderbook.NewConsolidatedBook(0, 1, 2, 3)
	bBook.ResetForSession(sessionID)

	bRisk := router.NewRiskEngine(router.RiskConfig{
		MaxOrderQty:           10_000,
		MaxOrderNotionalPaise: 50_00_00_000_00,
		MaxGrossExposurePaise: 50_00_00_000_000_00,
		MaxNetPosition:        1_000_000,
		PriceCollarBps:        500,
	})

	// Standardize agent count and per-agent capital equally across every competing user submission
	agentsPerCand := defaultAgentsPerCandidate
	if len(candidates)*agentsPerCand > maxTotalArenaUserAgents {
		agentsPerCand = max(5, maxTotalArenaUserAgents/len(candidates))
	}
	capPerAgent := totalCandidateCohortCap / float64(agentsPerCand)

	compiledMap := make(map[string]*agents.CompiledCustomStrategy, len(candidates))
	cohorts := make([]agents.CohortSpec, 0, len(candidates)+5)
	candidateByCohort := make(map[string]*candidateArenaState, len(candidates))

	for _, c := range candidates {
		c.compiled.ClearFault()
		c.brokers = nil
		c.equityCurve = make([]float64, 0, regime.Ticks/10+3)
		compiledMap[c.compiled.Definition.VersionID] = c.compiled
		candidateByCohort[c.cohortName] = c

		cohorts = append(cohorts, agents.CohortSpec{
			ID:               c.cohortName,
			Name:             c.cohortName,
			StrategyType:     "custom_dsl",
			CustomVersionID:  c.compiled.Definition.VersionID,
			Visibility:       "own",
			AgentCount:       agentsPerCand,
			MinCapitalRupees: capPerAgent,
			MaxCapitalRupees: capPerAgent,
			Params:           convertParamRanges(c.sub.Snapshot.AgentParams),
		})
	}

	// Native background liquidity providers, exogenous noise flow, and directional/mean-reverting flow
	momAgents := int(math.Round(36 * regime.VolScale))
	mrAgents := int(math.Round(45 / math.Max(1.0, regime.VolScale*0.85)))
	shockQtyMax := float64(math.Round(12 * regime.VolScale))

	cohorts = append(cohorts,
		agents.CohortSpec{
			ID:               "arena-hft-mm",
			Name:             "Arena HFT MM",
			StrategyType:     "market_maker",
			AgentCount:       14,
			MinCapitalRupees: 750_000,
			MaxCapitalRupees: 750_000,
			Params: map[string]agents.ParamRange{
				"halfSpreadBps": {Min: 2.0, Max: 4.0},
				"invSkewBps":    {Min: 2.0, Max: 5.0},
				"orderQty":      {Min: 15, Max: 25},
				"maxInventory":  {Min: 400, Max: 700},
			},
		},
		agents.CohortSpec{
			ID:               "arena-deep-mm",
			Name:             "Arena Deep-Book MM",
			StrategyType:     "market_maker",
			AgentCount:       12,
			MinCapitalRupees: 2_000_000,
			MaxCapitalRupees: 2_000_000,
			Params: map[string]agents.ParamRange{
				"halfSpreadBps": {Min: 10.0, Max: 26.0},
				"invSkewBps":    {Min: 1.0, Max: 3.0},
				"orderQty":      {Min: 50, Max: 100},
				"maxInventory":  {Min: 1200, Max: 2000},
			},
		},
		agents.CohortSpec{
			ID:               "arena-noise-flow",
			Name:             "Arena Noise Flow",
			StrategyType:     "noise_trader",
			AgentCount:       24,
			MinCapitalRupees: 150_000,
			MaxCapitalRupees: 150_000,
			Params: map[string]agents.ParamRange{
				"arrivalBps":  {Min: 1200, Max: 2000},
				"orderQty":    {Min: 1, Max: 5},
				"slippageBps": {Min: 15, Max: 30},
			},
		},
		agents.CohortSpec{
			ID:               "arena-mr",
			Name:             "Background Mean Reversion",
			StrategyType:     "mean_reversion",
			AgentCount:       mrAgents,
			MinCapitalRupees: 100_000,
			MaxCapitalRupees: 200_000,
			Params: map[string]agents.ParamRange{
				"lookback":     {Min: 12, Max: 45},
				"deviationBps": {Min: 4, Max: 18},
				"orderQty":     {Min: 2, Max: 10},
			},
		},
		agents.CohortSpec{
			ID:               "arena-mom",
			Name:             "Background Momentum",
			StrategyType:     "momentum",
			AgentCount:       momAgents,
			MinCapitalRupees: 100_000,
			MaxCapitalRupees: 200_000,
			Params: map[string]agents.ParamRange{
				"fastWindow":    {Min: 4, Max: 12},
				"slowWindow":    {Min: 16, Max: 42},
				"breakoutBps":   {Min: 3, Max: 14},
				"orderQty":      {Min: 2, Max: shockQtyMax},
				"cooldownTicks": {Min: 2, Max: 8},
			},
		},
	)

	p0Paise := int64(math.Round(regime.P0Rupees * 100.0))
	lastMid := p0Paise

	// Combine marketSeed with all participating snapshot hashes for deterministic seeding
	hashMix := evalDate + ":" + regime.ID
	for _, c := range candidates {
		hashMix += ":" + c.sub.SnapshotHash
	}
	combinedSeed := marketSeed ^ (deriveUint64Seed(hashMix) << 1)

	pop, err := agents.SpawnSociety(p0Paise, cohorts, uint8(len(venueAddrs)), combinedSeed, compiledMap)
	if err != nil {
		return err
	}

	// Bind each broker to its candidate cohort and record standardized initial equity
	for _, b := range pop.Brokers {
		if c, ok := candidateByCohort[b.Cohort]; ok {
			c.brokers = append(c.brokers, b)
		}
	}
	for _, c := range candidates {
		var initCash float64
		for _, b := range c.brokers {
			snap := b.Snapshot(lastMid, p0Paise)
			initCash += float64(snap.CashPaise) / 100.0
		}
		c.initialCap = initCash
		c.equityCurve = append(c.equityCurve, initCash)
	}

	gw, err := gateway.NewUDPGateway(sessionID, venueAddrs, "0.0.0.0:0", pop)
	if err != nil {
		return err
	}
	defer gw.Close()

	sor := router.NewSmartOrderRouter(bBook, bRisk, gw)
	gw.AttachSOR(sor)

	sessionStop := make(chan struct{})
	defer close(sessionStop)
	go gw.ListenExecReports(sessionStop)

	tickPorts := make(map[uint8]uint16, len(venueAddrs))
	for venueID := range venueAddrs {
		addr, err := net.ResolveUDPAddr("udp", "0.0.0.0:0")
		if err != nil {
			return err
		}
		conn, err := net.ListenUDP("udp", addr)
		if err != nil {
			return err
		}
		_ = conn.SetReadBuffer(4 * 1024 * 1024)
		defer conn.Close()

		tickPorts[venueID] = uint16(conn.LocalAddr().(*net.UDPAddr).Port)

		go func(c *net.UDPConn) {
			var buf [2048]byte
			for {
				select {
				case <-sessionStop:
					return
				default:
				}
				_ = c.SetReadDeadline(time.Now().Add(25 * time.Millisecond))
				n, _, err := c.ReadFromUDP(buf[:])
				if err != nil {
					continue
				}
				for off := 0; off+protocol.TickSize <= n; off += protocol.TickSize {
					var tick protocol.Tick
					if err := protocol.DecodeTick(buf[off:off+protocol.TickSize], &tick); err == nil {
						bBook.ApplyTick(tick)
						gw.ObserveTick(tick)
					}
				}
			}
		}(conn)
	}

	if err := gw.InitRemoteSessions(tickPorts); err != nil {
		return err
	}
	defer gw.DestroyRemoteSessions()

	var nextOrderID atomic.Uint64
	nextOrderID.Store(50_000_000)

	rng := rand.New(rand.NewSource(int64(marketSeed)))
	brokerOrder := make([]int, len(pop.Brokers))
	for i := range brokerOrder {
		brokerOrder[i] = i
	}
	openQuotes := make([]openPassiveOrder, 0, 4096)

	totalLoopTicks := warmupTicksPerRegime + regime.Ticks

	for rawTick := uint64(1); rawTick <= totalLoopTicks; rawTick++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		isWarmup := rawTick <= warmupTicksPerRegime
		effectiveTick := rawTick
		if !isWarmup {
			effectiveTick = rawTick - warmupTicksPerRegime
		}

		nbbo := bBook.GetNBBO()
		if nbbo.BestBid.Price > 0 && nbbo.BestAsk.Price > 0 {
			lastMid = (nbbo.BestBid.Price + nbbo.BestAsk.Price) / 2
		}

		for _, b := range pop.Brokers {
			if cand, isCand := candidateByCohort[b.Cohort]; isCand {
				if isWarmup || cand.disqualifiedErr != nil {
					continue
				}
			}
			b.AccrueTickCarry(lastMid)
		}

		keepIdx := 0
		for _, oq := range openQuotes {
			if !gw.IsOrderOpen(oq.orderID) {
				continue
			}
			if rawTick-oq.placedAt >= 25 {
				if err := gw.SendDirectOrder(protocol.OrderMsg{
					MsgType:  protocol.MsgCancelOrder,
					VenueID:  oq.venueID,
					BrokerID: oq.brokerID,
					OrderID:  oq.orderID,
				}); err != nil {
					openQuotes[keepIdx] = oq
					keepIdx++
				}
			} else {
				openQuotes[keepIdx] = oq
				keepIdx++
			}
		}
		openQuotes = openQuotes[:keepIdx]

		// Randomly interleave all background and competing user brokers on every tick
		rng.Shuffle(len(brokerOrder), func(i, j int) {
			brokerOrder[i], brokerOrder[j] = brokerOrder[j], brokerOrder[i]
		})

		nextAddOrderID := nextOrderID.Load()
		snap := agents.MarketSnapshot{
			TickNum:        effectiveTick,
			ReferencePrice: p0Paise,
			BestBid:        nbbo.BestBid.Price,
			BestAsk:        nbbo.BestAsk.Price,
			MidPrice:       lastMid,
			NumVenues:      uint8(len(venueAddrs)),
			ActiveOrderID:  &nextAddOrderID,
		}

		for _, idx := range brokerOrder {
			nextAddOrderID = nextOrderID.Load()
			b := pop.Brokers[idx]

			cand, isCand := candidateByCohort[b.Cohort]
			if isCand {
				if isWarmup || cand.disqualifiedErr != nil {
					continue
				}
			}

			intents := b.Strategy.OnTick(b, snap)
			if isCand {
				if fault := cand.compiled.LastFault(); fault != nil {
					cand.disqualifiedErr = fmt.Errorf("runtime fault in %s: %w", regime.Name, fault)
					openQuotes = purgeDisqualifiedQuotes(gw, openQuotes, cand.brokers)
					continue
				}
			}

			for _, intent := range intents {
				if intent.VenueID == 0 {
					gw.SetActiveBroker(b.ID)
					_, _, _ = sor.RouteOrder(router.ParentOrder{
						ClientOrderID: nextOrderID.Add(1),
						Side:          intent.Side,
						LimitPrice:    intent.LimitPrice,
						Qty:           intent.Qty,
					})
				} else {
					if !b.CanAffordAndReserve(intent.Side, intent.LimitPrice, intent.Qty) {
						continue
					}
					oid := nextOrderID.Add(1)
					if err := gw.SendDirectOrder(protocol.OrderMsg{
						MsgType:   protocol.MsgNewOrder,
						VenueID:   intent.VenueID,
						Side:      intent.Side,
						OrderType: intent.OrderType,
						BrokerID:  b.ID,
						OrderID:   oid,
						Price:     intent.LimitPrice,
						Qty:       intent.Qty,
					}); err != nil {
						b.ReleaseReservation(intent.Side, intent.LimitPrice, intent.Qty)
					} else {
						openQuotes = append(openQuotes, openPassiveOrder{
							orderID:  oid,
							venueID:  intent.VenueID,
							brokerID: b.ID,
							placedAt: rawTick,
						})
					}
				}
			}
		}

		if err := gw.SyncTickBarrier(ctx, rawTick, 350*time.Millisecond); err != nil {
			return fmt.Errorf("lock-step barrier failed at tick %d: %w", rawTick, err)
		}

		if !isWarmup && (effectiveTick%10 == 0 || effectiveTick == regime.Ticks) {
			for _, c := range candidates {
				if c.disqualifiedErr != nil {
					continue
				}
				c.equityCurve = append(c.equityCurve, candidateEquityRupees(c, lastMid, p0Paise))
			}
		}
	}

	if gaps := gw.SequenceGaps(); gaps > 0 {
		return fmt.Errorf("detected %d dropped execution report packets during shared arena run", gaps)
	}

	// End-of-regime participation check, forced inventory liquidation, and scoring per candidate
	nbbo := bBook.GetNBBO()
	for _, c := range candidates {
		if c.disqualifiedErr != nil {
			continue
		}

		var regimeFills uint64
		for _, b := range c.brokers {
			bFills, _ := gw.BrokerFillStats(b.ID)
			regimeFills += bFills
		}
		if regimeFills < minFillsPerRegime {
			c.disqualifiedErr = fmt.Errorf("insufficient participation in %s: %d fills (minimum %d required)",
				regime.Name, regimeFills, minFillsPerRegime)
			continue
		}

		hadResidual := false
		for _, b := range c.brokers {
			inv := b.GetInventory()
			if inv > 0 {
				hadResidual = true
				exitPx := nbbo.BestBid.Price
				if exitPx <= 0 {
					exitPx = lastMid
				}
				exitPx = int64(math.Round(float64(exitPx) * (1.0 - forcedLiquidationBps/10_000.0)))
				b.ForceLiquidate(exitPx)
			} else if inv < 0 {
				hadResidual = true
				exitPx := nbbo.BestAsk.Price
				if exitPx <= 0 {
					exitPx = lastMid
				}
				exitPx = int64(math.Round(float64(exitPx) * (1.0 + forcedLiquidationBps/10_000.0)))
				b.ForceLiquidate(exitPx)
			}
		}
		if hadResidual && len(c.equityCurve) > 0 {
			c.equityCurve[len(c.equityCurve)-1] = candidateEquityRupees(c, lastMid, p0Paise)
		}

		retPct, sharpe, sortino, maxDD, stepRets, pos, steps := scoreEquityCurve(c.equityCurve, c.initialCap, regimeFills)
		c.regimeResults = append(c.regimeResults, store.RegimeResult{
			RegimeName:  regime.Name,
			ReturnPct:   round2(retPct),
			SharpeRatio: round2(sharpe),
			Sortino:     round2(sortino),
			MaxDrawdown: round2(maxDD),
			Fills:       regimeFills,
		})
		c.allStepReturns = append(c.allStepReturns, stepRets...)
		c.sumSharpe += sharpe
		c.sumSortino += sortino
		c.sumReturn += retPct
		if maxDD > c.worstDD {
			c.worstDD = maxDD
		}
		c.totalFills += regimeFills
		c.posSteps += pos
		c.allSteps += steps
	}

	return nil
}

func purgeDisqualifiedQuotes(gw *gateway.UDPGateway, openQuotes []openPassiveOrder, brokers []*agents.Broker) []openPassiveOrder {
	disqIDs := make(map[uint32]struct{}, len(brokers))
	for _, b := range brokers {
		disqIDs[b.ID] = struct{}{}
	}
	keepIdx := 0
	for _, oq := range openQuotes {
		if !gw.IsOrderOpen(oq.orderID) {
			continue
		}
		if _, isDisq := disqIDs[oq.brokerID]; isDisq {
			_ = gw.SendDirectOrder(protocol.OrderMsg{
				MsgType:  protocol.MsgCancelOrder,
				VenueID:  oq.venueID,
				BrokerID: oq.brokerID,
				OrderID:  oq.orderID,
			})
			continue
		}
		openQuotes[keepIdx] = oq
		keepIdx++
	}
	return openQuotes[:keepIdx]
}

func candidateEquityRupees(c *candidateArenaState, lastMid, p0Paise int64) float64 {
	var pnlRupees float64
	for _, b := range c.brokers {
		snap := b.Snapshot(lastMid, p0Paise)
		pnlRupees += float64(snap.PnLPaise) / 100.0
	}
	return c.initialCap + pnlRupees
}

func convertParamRanges(raw any) map[string]agents.ParamRange {
	if raw == nil {
		return nil
	}
	if typed, ok := raw.(map[string]agents.ParamRange); ok {
		return typed
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var out map[string]agents.ParamRange
	if err := json.Unmarshal(b, &out); err != nil {
		return nil
	}
	return out
}

func safeShortHash(h string) string {
	h = strings.TrimSpace(h)
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

func scoreEquityCurve(
	curve []float64,
	initialCap float64,
	fills uint64,
) (retPct, sharpe, sortino, maxDDPct float64, stepReturns []float64, posSteps, totalSteps int) {
	if len(curve) < 2 || initialCap <= 0 {
		return 0, 0, 0, 0, nil, 0, 0
	}

	finalEq := curve[len(curve)-1]
	retPct = ((finalEq - initialCap) / initialCap) * 100.0

	peak := initialCap
	stepReturns = make([]float64, 0, len(curve)-1)
	for i := 1; i < len(curve); i++ {
		if curve[i] > peak {
			peak = curve[i]
		}
		dd := ((peak - curve[i]) / peak) * 100.0
		if dd > maxDDPct {
			maxDDPct = dd
		}
		if curve[i-1] > 0 {
			r := (curve[i] - curve[i-1]) / curve[i-1]
			stepReturns = append(stepReturns, r)
			totalSteps++
			if r > 0 {
				posSteps++
			}
		}
	}

	if fills == 0 || len(stepReturns) < 2 {
		return retPct, 0, 0, maxDDPct, stepReturns, posSteps, totalSteps
	}

	var sum float64
	for _, r := range stepReturns {
		sum += r
	}
	mean := sum / float64(len(stepReturns))

	var sqDiff, downsideSq float64
	for _, r := range stepReturns {
		d := r - mean
		sqDiff += d * d
		if r < 0 {
			downsideSq += r * r
		}
	}

	std := math.Sqrt(sqDiff / float64(len(stepReturns)-1))
	effectiveStd := math.Max(std, stepVolFloor)
	sharpe = (mean / effectiveStd) * math.Sqrt(252.0)

	downsideDev := math.Max(math.Sqrt(downsideSq/float64(len(stepReturns))), stepVolFloor)
	sortino = (mean / downsideDev) * math.Sqrt(252.0)

	return retPct, sharpe, sortino, maxDDPct, stepReturns, posSteps, totalSteps
}

func round2(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*100) / 100
}

func round4(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*10000) / 10000
}
