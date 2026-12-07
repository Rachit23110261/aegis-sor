package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math"
	"math/rand"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Rachit23110261/aegis-sor.git/internal/agents"
	"github.com/Rachit23110261/aegis-sor.git/internal/api"
	"github.com/Rachit23110261/aegis-sor.git/internal/benchmark"
	"github.com/Rachit23110261/aegis-sor.git/internal/gateway"
	"github.com/Rachit23110261/aegis-sor.git/internal/orderbook"
	"github.com/Rachit23110261/aegis-sor.git/internal/protocol"
	"github.com/Rachit23110261/aegis-sor.git/internal/router"
	"github.com/Rachit23110261/aegis-sor.git/internal/store"
	"github.com/Rachit23110261/aegis-sor.git/internal/telemetry"
)

type openPassiveOrder struct {
	orderID  uint64
	venueID  uint8
	brokerID uint32
	placedAt uint64
}

func main() {
	loadDotEnv(".env")
	loadDotEnv(filepath.Join("web", ".env.local"))
	if os.Getenv("GOOGLE_CLIENT_ID") == "" {
		if viteID := os.Getenv("VITE_GOOGLE_CLIENT_ID"); viteID != "" {
			_ = os.Setenv("GOOGLE_CLIENT_ID", viteID)
		}
	}

	httpAddr := flag.String("http", ":8080", "HTTP/WebSocket telemetry listen address")
	v1Addr := flag.String("v1", "127.0.0.1:9101", "Venue 1 (NSE-SIM) matching engine address")
	v2Addr := flag.String("v2", "127.0.0.1:9102", "Venue 2 (BSE-SIM) matching engine address")
	v3Addr := flag.String("v3", "127.0.0.1:9103", "Venue 3 (MSE-SIM) matching engine address")
	flag.Parse()

	initCtx, initCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer initCancel()

	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres://aegis:aegis_dev_password@localhost:5432/aegis_sor?sslmode=disable"
	}

	pgStore, err := store.NewPostgresStore(initCtx, dbURL)
	if err != nil {
		log.Fatalf("postgres init failed: %v", err)
	}
	defer pgStore.Close()

	if err := pgStore.Migrate(initCtx); err != nil {
		log.Fatalf("postgres migration failed: %v", err)
	}

	devBypass := os.Getenv("DEV_AUTH_BYPASS") == "true"
	apiSrv := api.NewServer(pgStore, os.Getenv("GOOGLE_CLIENT_ID"), devBypass)

	venueAddrs := map[uint8]string{
		1: *v1Addr,
		2: *v2Addr,
		3: *v3Addr,
	}

	stopCh := make(chan struct{})
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	book := orderbook.NewConsolidatedBook(0, 1, 2, 3)
	riskEngine := router.NewRiskEngine(router.RiskConfig{
		MaxOrderQty:           10_000,
		MaxOrderNotionalPaise: 50_00_00_000_00,     // ₹50 Cr per-order cap for high-P0 & HNI cohorts
		MaxGrossExposurePaise: 50_00_00_000_000_00, // ₹5,000 Cr gross exposure cap
		MaxNetPosition:        1_000_000,
		PriceCollarBps:        500,
	})

	hub := telemetry.NewHub(book, riskEngine)
	hub.SetStore(pgStore, devBypass)
	hub.SetStartHandler(func(ctx context.Context, cfg telemetry.SimConfig) {
		runSimulationSession(ctx, cfg, venueAddrs, book, riskEngine, hub)
	})
	lbRunner := benchmark.NewRunner(pgStore, func(
		ctx context.Context,
		regime benchmark.RegimeSpec,
		candidate *agents.CompiledCustomStrategy,
	) (benchmark.RegimeSimOutcome, error) {
		return runBenchmarkRegime(ctx, regime, candidate, venueAddrs)
	})
	lbHandler := api.NewLeaderboardHandler(pgStore, lbRunner, devBypass)

	hub.StartServer(*httpAddr, stopCh, func(mux *http.ServeMux, wrap func(http.HandlerFunc) http.HandlerFunc) {
		apiSrv.RegisterRoutes(mux)
		lbHandler.RegisterRoutes(mux, wrap)
	})

	fmt.Printf("=== AegisSOR Multi-Tenant Execution Gateway Ready ===\n")
	fmt.Printf("Connected Venues: V1=%s | V2=%s | V3=%s\n", *v1Addr, *v2Addr, *v3Addr)
	fmt.Printf("Telemetry & Control UI Server: http://localhost%s\n", *httpAddr)

	<-sigCh
	fmt.Println("\nShutting down gateway...")
	close(stopCh)
}

func loadDotEnv(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.Trim(strings.TrimSpace(val), `"'`)
		if os.Getenv(key) == "" {
			_ = os.Setenv(key, val)
		}
	}
}

func runSimulationSession(
	ctx context.Context,
	cfg telemetry.SimConfig,
	venueAddrs map[uint8]string,
	book *orderbook.ConsolidatedBook,
	riskEngine *router.RiskEngine,
	hub *telemetry.Hub,
) {
	hub.SetRunning(true)

	sessionID := uint64(time.Now().UnixNano())
	book.ResetForSession(sessionID)
	riskEngine.Reset()

	p0Paise := int64(math.Round(cfg.P0Rupees * 100.0))
	lastMid := p0Paise

	var tickNum uint64
	var pop *agents.Population
	var gw *gateway.UDPGateway
	var sor *router.SmartOrderRouter

	publishSnapshot := func(t uint64) {
		if pop == nil || gw == nil || sor == nil {
			return
		}
		nbbo := book.GetNBBO()
		orders, reports, fills, vol := gw.Stats()

		statsByCohort := make(map[string]*telemetry.CohortMetrics, len(pop.CohortOrder))
		for _, name := range pop.CohortOrder {
			statsByCohort[name] = &telemetry.CohortMetrics{Name: name}
		}

		for _, b := range pop.Brokers {
			cm, ok := statsByCohort[b.Cohort]
			if !ok {
				cm = &telemetry.CohortMetrics{Name: b.Cohort}
				statsByCohort[b.Cohort] = cm
				pop.CohortOrder = append(pop.CohortOrder, b.Cohort)
			}
			snap := b.Snapshot(lastMid, p0Paise)
			cm.AgentCount++
			cm.TotalPnL += float64(snap.PnLPaise) / 100.0
			cm.NetInventory += snap.Inventory
			cm.TotalCash += float64(snap.CashPaise) / 100.0
		}

		cohortsOut := make([]telemetry.CohortMetrics, 0, len(pop.CohortOrder))
		for _, name := range pop.CohortOrder {
			if cm, ok := statsByCohort[name]; ok {
				cohortsOut = append(cohortsOut, *cm)
			}
		}

		hub.Publish(telemetry.TickTelemetry{
			TimestampMs: time.Now().UnixMilli(),
			Tick:        t,
			TotalTicks:  cfg.TotalTicks,
			ReferenceP0: float64(p0Paise) / 100.0,
			MidPrice:    float64(lastMid) / 100.0,
			BestBid:     float64(nbbo.BestBid.Price) / 100.0,
			BestBidVnu:  nbbo.BestBid.VenueID,
			BestAsk:     float64(nbbo.BestAsk.Price) / 100.0,
			BestAskVnu:  nbbo.BestAsk.VenueID,
			Spread:      float64(nbbo.Spread) / 100.0,
			OrdersSent:  orders,
			ReportsRecv: reports,
			Fills:       fills,
			Volume:      vol,
			SORParents:  sor.ParentOrdersRouted.Load(),
			SORChildren: sor.ChildOrdersSent.Load(),
			RiskChecked: riskEngine.OrdersChecked.Load(),
			RiskRejects: riskEngine.OrdersRejected.Load(),
			Venues:      book.GetDepthSnapshot(8),
			Cohorts:     cohortsOut,
		})
	}

	var err error
	pop, err = agents.SpawnSociety(p0Paise, cfg.Cohorts, uint8(len(venueAddrs)), cfg.Seed, cfg.CompiledCustomAlphas)
	if err != nil {
		hub.SetRunning(false)
		log.Printf("spawn society error: %v", err)
		return
	}

	gw, err = gateway.NewUDPGateway(sessionID, venueAddrs, "0.0.0.0:0", pop)
	if err != nil {
		hub.SetRunning(false)
		log.Printf("init udp gateway error: %v", err)
		return
	}
	defer gw.Close()

	sor = router.NewSmartOrderRouter(book, riskEngine, gw)
	gw.AttachSOR(sor)

	sessionStop := make(chan struct{})
	defer close(sessionStop)
	go gw.ListenExecReports(sessionStop)

	tickPorts := make(map[uint8]uint16, len(venueAddrs))
	for venueID := range venueAddrs {
		addr, err := net.ResolveUDPAddr("udp", "0.0.0.0:0")
		if err != nil {
			hub.SetRunning(false)
			log.Printf("resolve ephemeral tick addr: %v", err)
			return
		}
		conn, err := net.ListenUDP("udp", addr)
		if err != nil {
			hub.SetRunning(false)
			log.Printf("listen ephemeral tick udp: %v", err)
			return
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
				_ = c.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
				n, _, err := c.ReadFromUDP(buf[:])
				if err != nil {
					continue
				}
				for off := 0; off+protocol.TickSize <= n; off += protocol.TickSize {
					var tick protocol.Tick
					if err := protocol.DecodeTick(buf[off:off+protocol.TickSize], &tick); err == nil {
						book.ApplyTick(tick)
					}
				}
			}
		}(conn)
	}

	if err := gw.InitRemoteSessions(tickPorts); err != nil {
		hub.SetRunning(false)
		log.Printf("init remote sessions error: %v", err)
		return
	}
	defer gw.DestroyRemoteSessions()

	defer func() {
		hub.SetRunning(false)
		publishSnapshot(tickNum)
	}()

	fmt.Printf("[Session %d Started] P0: ₹%.2f | Cohorts: %d | Brokers: %d | Ticks: %d | Pace: %dms | Seed: %d\n",
		sessionID, cfg.P0Rupees, len(pop.CohortOrder), len(pop.Brokers), cfg.TotalTicks, cfg.TickInterval, cfg.Seed)

	publishSnapshot(0)

	var nextOrderID atomic.Uint64
	nextOrderID.Store(10_000_000)

	rng := rand.New(rand.NewSource(int64(cfg.Seed)))
	brokerOrder := make([]int, len(pop.Brokers))
	for i := range brokerOrder {
		brokerOrder[i] = i
	}

	var tickCh <-chan time.Time
	if cfg.TickInterval > 0 {
		ticker := time.NewTicker(time.Duration(cfg.TickInterval) * time.Millisecond)
		defer ticker.Stop()
		tickCh = ticker.C
	}

	openQuotes := make([]openPassiveOrder, 0, 4096)

	for {
		if cfg.TotalTicks > 0 && tickNum >= cfg.TotalTicks {
			break
		}

		if tickCh != nil {
			select {
			case <-ctx.Done():
				fmt.Printf("[Session %d Stopped]\n", sessionID)
				return
			case <-tickCh:
			}
		} else {
			select {
			case <-ctx.Done():
				fmt.Printf("[Session %d Stopped]\n", sessionID)
				return
			default:
			}
		}

		if hub.IsPaused() {
			time.Sleep(25 * time.Millisecond)
			continue
		}
		tickNum++

		nbbo := book.GetNBBO()
		mid := lastMid
		if nbbo.BestBid.Price > 0 && nbbo.BestAsk.Price > 0 {
			mid = (nbbo.BestBid.Price + nbbo.BestAsk.Price) / 2
			lastMid = mid
		}

		keepIdx := 0
		for _, oq := range openQuotes {
			if !gw.IsOrderOpen(oq.orderID) {
				continue
			}
			if tickNum-oq.placedAt >= 25 {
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

		if !riskEngine.IsKillSwitchActive() {
			rng.Shuffle(len(brokerOrder), func(i, j int) {
				brokerOrder[i], brokerOrder[j] = brokerOrder[j], brokerOrder[i]
			})

			nextAddOrderID := nextOrderID.Load()
			snap := agents.MarketSnapshot{
				TickNum:        tickNum,
				ReferencePrice: p0Paise,
				BestBid:        nbbo.BestBid.Price,
				BestAsk:        nbbo.BestAsk.Price,
				MidPrice:       mid,
				NumVenues:      uint8(len(venueAddrs)),
				ActiveOrderID:  &nextAddOrderID,
			}

			for _, idx := range brokerOrder {
				nextAddOrderID = nextOrderID.Load()
				b := pop.Brokers[idx]
				intents := b.Strategy.OnTick(b, snap)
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
								placedAt: tickNum,
							})
						}
					}
				}
			}
		}

		if tickNum%10 == 0 || (cfg.TotalTicks > 0 && tickNum == cfg.TotalTicks) {
			publishSnapshot(tickNum)
		}
	}

	fmt.Printf("[Session %d Complete] Finished %d ticks.\n", sessionID, tickNum)
}

func runBenchmarkRegime(
	ctx context.Context,
	regime benchmark.RegimeSpec,
	candidate *agents.CompiledCustomStrategy,
	venueAddrs map[uint8]string,
) (benchmark.RegimeSimOutcome, error) {
	sessionID := uint64(time.Now().UnixNano())
	bBook := orderbook.NewConsolidatedBook(0, 1, 2, 3)
	bBook.ResetForSession(sessionID)

	bRisk := router.NewRiskEngine(router.RiskConfig{
		MaxOrderQty:           10_000,
		MaxOrderNotionalPaise: 50_00_00_000_00,
		MaxGrossExposurePaise: 50_00_00_000_000_00,
		MaxNetPosition:        1_000_000,
		PriceCollarBps:        500,
	})

	mmCompiled, err := agents.CompileCustomStrategy(agents.CustomStrategyDefinition{
		VersionID:    "benchmark-mm-v1",
		StrategyID:   "benchmark-mm",
		StrategyName: "Benchmark Liquidity Provider",
		VersionNum:   1,
		DSLSource: json.RawMessage(`{
			"language": "aegis-script",
			"code": "def on_tick(ctx):\n    if ctx.inventory < 600:\n        ctx.buy_limit(offset_bps=-3.0, qty=20, routing=\"PASSIVE_ALL_VENUES\")\n    if ctx.inventory > -600:\n        ctx.sell_limit(offset_bps=3.0, qty=20, routing=\"PASSIVE_ALL_VENUES\")\n"
		}`),
		IsLiquidityProvider: true,
	})
	if err != nil {
		return benchmark.RegimeSimOutcome{}, fmt.Errorf("compile benchmark mm: %w", err)
	}

	compiledMap := map[string]*agents.CompiledCustomStrategy{
		candidate.Definition.VersionID:  candidate,
		mmCompiled.Definition.VersionID: mmCompiled,
	}

	momAgents := int(math.Round(40 * regime.VolScale))
	mrAgents := int(math.Round(50 / math.Max(1.0, regime.VolScale*0.85)))
	shockQtyMax := int(math.Round(12 * regime.VolScale))

	cohortsJSON := fmt.Sprintf(`[
		{
			"name": "Candidate Alpha",
			"strategyType": "custom_dsl",
			"customVersionId": %q,
			"visibility": "own",
			"agentCount": 25,
			"minCapitalRupees": 100000,
			"maxCapitalRupees": 200000,
			"params": {}
		},
		{
			"name": "Benchmark Market Maker",
			"strategyType": "custom_dsl",
			"customVersionId": %q,
			"visibility": "own",
			"agentCount": 20,
			"minCapitalRupees": 500000,
			"maxCapitalRupees": 1000000,
			"params": {}
		},
		{
			"name": "Background Mean Reversion",
			"strategyType": "mean_reversion",
			"agentCount": %d,
			"minCapitalRupees": 50000,
			"maxCapitalRupees": 150000,
			"params": {
				"lookback": { "min": 12, "max": 45 },
				"deviationBps": { "min": 4, "max": 18 },
				"orderQty": { "min": 2, "max": 10 }
			}
		},
		{
			"name": "Background Momentum",
			"strategyType": "momentum",
			"agentCount": %d,
			"minCapitalRupees": 50000,
			"maxCapitalRupees": 200000,
			"params": {
				"fastWindow": { "min": 4, "max": 12 },
				"slowWindow": { "min": 16, "max": 42 },
				"breakoutBps": { "min": 3, "max": 14 },
				"orderQty": { "min": 2, "max": %d },
				"cooldownTicks": { "min": 2, "max": 8 }
			}
		}
	]`,
		candidate.Definition.VersionID,
		mmCompiled.Definition.VersionID,
		mrAgents,
		momAgents,
		shockQtyMax,
	)

	var cohorts []agents.CohortSpec
	if err := json.Unmarshal([]byte(cohortsJSON), &cohorts); err != nil {
		return benchmark.RegimeSimOutcome{}, fmt.Errorf("decode benchmark cohorts: %w", err)
	}

	p0Paise := int64(math.Round(regime.P0Rupees * 100.0))
	lastMid := p0Paise

	pop, err := agents.SpawnSociety(p0Paise, cohorts, uint8(len(venueAddrs)), regime.Seed, compiledMap)
	if err != nil {
		return benchmark.RegimeSimOutcome{}, fmt.Errorf("spawn benchmark society: %w", err)
	}

	gw, err := gateway.NewUDPGateway(sessionID, venueAddrs, "0.0.0.0:0", pop)
	if err != nil {
		return benchmark.RegimeSimOutcome{}, fmt.Errorf("init benchmark gateway: %w", err)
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
			return benchmark.RegimeSimOutcome{}, err
		}
		conn, err := net.ListenUDP("udp", addr)
		if err != nil {
			return benchmark.RegimeSimOutcome{}, err
		}
		_ = conn.SetReadBuffer(2 * 1024 * 1024)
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
					}
				}
			}
		}(conn)
	}

	if err := gw.InitRemoteSessions(tickPorts); err != nil {
		return benchmark.RegimeSimOutcome{}, fmt.Errorf("init benchmark remote sessions: %w", err)
	}
	defer gw.DestroyRemoteSessions()

	candidateStats := func() (cashRupees float64, pnlRupees float64) {
		for _, b := range pop.Brokers {
			if b.Cohort != "Candidate Alpha" {
				continue
			}
			snap := b.Snapshot(lastMid, p0Paise)
			cashRupees += float64(snap.CashPaise) / 100.0
			pnlRupees += float64(snap.PnLPaise) / 100.0
		}
		return cashRupees, pnlRupees
	}

	initialCap, _ := candidateStats()
	equityCurve := make([]float64, 0, regime.Ticks/10+2)
	equityCurve = append(equityCurve, initialCap)

	var nextOrderID atomic.Uint64
	nextOrderID.Store(50_000_000)

	rng := rand.New(rand.NewSource(int64(regime.Seed)))
	brokerOrder := make([]int, len(pop.Brokers))
	for i := range brokerOrder {
		brokerOrder[i] = i
	}
	openQuotes := make([]openPassiveOrder, 0, 2048)

	for tickNum := uint64(1); tickNum <= regime.Ticks; tickNum++ {
		select {
		case <-ctx.Done():
			return benchmark.RegimeSimOutcome{}, ctx.Err()
		default:
		}

		nbbo := bBook.GetNBBO()
		if nbbo.BestBid.Price > 0 && nbbo.BestAsk.Price > 0 {
			lastMid = (nbbo.BestBid.Price + nbbo.BestAsk.Price) / 2
		}

		keepIdx := 0
		for _, oq := range openQuotes {
			if !gw.IsOrderOpen(oq.orderID) {
				continue
			}
			if tickNum-oq.placedAt >= 25 {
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

		rng.Shuffle(len(brokerOrder), func(i, j int) {
			brokerOrder[i], brokerOrder[j] = brokerOrder[j], brokerOrder[i]
		})

		nextAddOrderID := nextOrderID.Load()
		snap := agents.MarketSnapshot{
			TickNum:        tickNum,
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
			intents := b.Strategy.OnTick(b, snap)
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
							placedAt: tickNum,
						})
					}
				}
			}
		}

		if tickNum%10 == 0 || tickNum == regime.Ticks {
			_, pnl := candidateStats()
			equityCurve = append(equityCurve, initialCap+pnl)
		}
	}

	_, _, totalFills, _ := gw.Stats()
	return benchmark.RegimeSimOutcome{
		EquityCurve: equityCurve,
		InitialCap:  initialCap,
		TotalFills:  totalFills,
	}, nil
}
