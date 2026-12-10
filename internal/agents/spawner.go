package agents

import (
	"fmt"
	"math"
	"math/rand/v2"
	"sort"
	"strings"
	"sync"
)

const (
	// MaxSocietyAgents caps total spawned brokers per session to prevent accidental OOMs.
	MaxSocietyAgents = 5_000
	// MaxCapitalPaise caps per-broker initial cash at ₹10,000 Cr to prevent int64 arithmetic overflow.
	MaxCapitalPaise int64 = 10_000_00_00_000_00
)

// ParamRange defines a [Min, Max] interval sampled uniformly per broker.
type ParamRange struct {
	Min float64 `json:"min"`
	Max float64 `json:"max"`
}

// StrategyParamSpec describes a single tunable parameter for a strategy.
type StrategyParamSpec struct {
	Key        string  `json:"key"`
	Label      string  `json:"label"`
	Unit       string  `json:"unit"`
	Kind       string  `json:"kind"` // "int" or "float"
	Step       float64 `json:"step"`
	DefaultMin float64 `json:"defaultMin"`
	DefaultMax float64 `json:"defaultMax"`
}

// StrategyDescriptor defines a registered strategy and its own parameter schema.
type StrategyDescriptor struct {
	Type   string              `json:"type"`
	Label  string              `json:"label"`
	Params []StrategyParamSpec `json:"params"`
}

// CohortSpec defines one trader group inside the Broker Strategy Society.
type CohortSpec struct {
	ID               string                `json:"id"`
	Name             string                `json:"name"`
	StrategyType     string                `json:"strategyType"`
	CustomVersionID  string                `json:"customVersionId,omitempty"`
	Visibility       string                `json:"visibility,omitempty"` // "own" or "blackbox"
	AgentCount       int                   `json:"agentCount"`
	MinCapitalRupees float64               `json:"minCapitalRupees"`
	MaxCapitalRupees float64               `json:"maxCapitalRupees"`
	Params           map[string]ParamRange `json:"params"`
}

// StrategyBuildContext passes per-broker randomized capital, cohort [Min, Max] ranges,
// and deterministic RNG into any registered strategy factory.
type StrategyBuildContext struct {
	BrokerID         uint32
	NumVenues        uint8
	InitialCashPaise int64
	P0Paise          int64
	ParamRanges      map[string]ParamRange
	RNG              *rand.Rand
}

func sanitizeFinite(v, fallback float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return fallback
	}
	return v
}

func (c StrategyBuildContext) rangeFor(key string, fallbackLo, fallbackHi float64) (float64, float64) {
	if fallbackHi < fallbackLo {
		fallbackLo, fallbackHi = fallbackHi, fallbackLo
	}
	if r, ok := c.ParamRanges[key]; ok {
		lo := sanitizeFinite(r.Min, fallbackLo)
		hi := sanitizeFinite(r.Max, fallbackHi)
		if hi < lo {
			lo, hi = hi, lo
		}
		return lo, hi
	}
	return fallbackLo, fallbackHi
}

// SampleInt draws a unique integer in [Min, Max] for this broker.
func (c StrategyBuildContext) SampleInt(key string, fallbackLo, fallbackHi int) int {
	loF, hiF := c.rangeFor(key, float64(fallbackLo), float64(fallbackHi))
	lo := int(math.Round(loF))
	hi := int(math.Round(hiF))
	if hi <= lo {
		return lo
	}
	span := uint64(hi) - uint64(lo)
	if span == math.MaxUint64 {
		return lo + int(c.RNG.Uint64())
	}
	return lo + int(c.RNG.Uint64N(span+1))
}

// SampleUint draws a unique unsigned integer in [Min, Max] for this broker.
func (c StrategyBuildContext) SampleUint(key string, fallbackLo, fallbackHi uint64) uint64 {
	loF, hiF := c.rangeFor(key, float64(fallbackLo), float64(fallbackHi))
	lo := uint64(math.Max(0, math.Round(loF)))
	hi := uint64(math.Max(0, math.Round(hiF)))
	if hi <= lo {
		return lo
	}
	span := hi - lo
	if span == math.MaxUint64 {
		return lo + c.RNG.Uint64()
	}
	return lo + c.RNG.Uint64N(span+1)
}

// SampleFloat draws a unique float64 in [Min, Max] for this broker.
func (c StrategyBuildContext) SampleFloat(key string, fallbackLo, fallbackHi float64) float64 {
	lo, hi := c.rangeFor(key, fallbackLo, fallbackHi)
	if hi <= lo {
		return lo
	}
	return lo + c.RNG.Float64()*(hi-lo)
}

// SampleAffordableOrderQty samples OrderQty from [Min, Max] and caps it by the broker's
// initial share buying power (if >= 1 share) so retail brokers still participate.
func (c StrategyBuildContext) SampleAffordableOrderQty(key string, fallbackLo, fallbackHi uint64) uint64 {
	qty := max(uint64(1), c.SampleUint(key, fallbackLo, fallbackHi))
	if c.P0Paise > 0 && c.InitialCashPaise >= c.P0Paise {
		maxAffordable := uint64(c.InitialCashPaise / c.P0Paise)
		if qty > maxAffordable {
			qty = maxAffordable
		}
	}
	return max(uint64(1), qty)
}

// StrategyFactory constructs a unique Strategy instance for a single broker.
type StrategyFactory func(ctx StrategyBuildContext) Strategy

type registeredStrategy struct {
	desc    StrategyDescriptor
	factory StrategyFactory
}

var (
	registryMu sync.RWMutex
	registry   = make(map[string]registeredStrategy)
)

// RegisterStrategy registers a strategy descriptor and its randomized per-broker factory.
func RegisterStrategy(desc StrategyDescriptor, factory StrategyFactory) {
	registryMu.Lock()
	defer registryMu.Unlock()
	registry[desc.Type] = registeredStrategy{
		desc:    desc,
		factory: factory,
	}
}

// ListRegisteredStrategies returns all registered strategies sorted by label for the UI.
func ListRegisteredStrategies() []StrategyDescriptor {
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := make([]StrategyDescriptor, 0, len(registry))
	for _, entry := range registry {
		out = append(out, entry.desc)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Label != out[j].Label {
			return out[i].Label < out[j].Label
		}
		return out[i].Type < out[j].Type
	})
	return out
}

func getStrategyFactory(strategyType string) (StrategyFactory, error) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	entry, ok := registry[strategyType]
	if !ok {
		return nil, fmt.Errorf("unknown strategy type: %q", strategyType)
	}
	return entry.factory, nil
}

func init() {
	RegisterStrategy(
		StrategyDescriptor{
			Type:  "market_maker",
			Label: "Market Maker (Liquidity)",
			Params: []StrategyParamSpec{
				{Key: "halfSpreadBps", Label: "Half Spread", Unit: "bps", Kind: "float", Step: 0.5, DefaultMin: 2.5, DefaultMax: 18.0},
				{Key: "invSkewBps", Label: "Inventory Skew", Unit: "bps", Kind: "float", Step: 0.5, DefaultMin: 1.0, DefaultMax: 6.0},
				{Key: "orderQty", Label: "Quote Qty", Unit: "sh", Kind: "int", Step: 1, DefaultMin: 10, DefaultMax: 60},
				{Key: "maxInventory", Label: "Max Inventory", Unit: "sh", Kind: "int", Step: 50, DefaultMin: 400, DefaultMax: 1500},
			},
		},
		func(ctx StrategyBuildContext) Strategy {
			return NewMarketMakerStrategy(MarketMakerParams{
				HalfSpreadBps: ctx.SampleFloat("halfSpreadBps", 2.5, 18.0),
				InvSkewBps:    ctx.SampleFloat("invSkewBps", 1.0, 6.0),
				OrderQty:      ctx.SampleAffordableOrderQty("orderQty", 10, 60),
				MaxInventory:  int64(max(10, ctx.SampleInt("maxInventory", 400, 1500))),
				NumVenues:     max(uint8(1), ctx.NumVenues),
				Seed:          ctx.RNG.Uint64(),
			})
		},
	)

	RegisterStrategy(
		StrategyDescriptor{
			Type:  "mean_reversion",
			Label: "Mean Reversion",
			Params: []StrategyParamSpec{
				{Key: "lookback", Label: "Lookback", Unit: "ticks", Kind: "int", Step: 1, DefaultMin: 15, DefaultMax: 80},
				{Key: "deviationBps", Label: "Deviation", Unit: "bps", Kind: "float", Step: 1, DefaultMin: 10, DefaultMax: 55},
				{Key: "orderQty", Label: "Order Qty", Unit: "sh", Kind: "int", Step: 1, DefaultMin: 1, DefaultMax: 25},
			},
		},
		func(ctx StrategyBuildContext) Strategy {
			numVenues := max(uint8(1), ctx.NumVenues)
			return NewMeanReversionStrategy(MeanReversionParams{
				Lookback:     max(2, ctx.SampleInt("lookback", 15, 80)),
				DeviationBps: ctx.SampleFloat("deviationBps", 10.0, 55.0),
				OrderQty:     ctx.SampleAffordableOrderQty("orderQty", 1, 25),
				PreferredVnu: uint8((ctx.BrokerID % uint32(numVenues)) + 1),
				Seed:         ctx.RNG.Uint64(),
			})
		},
	)

	RegisterStrategy(
		StrategyDescriptor{
			Type:  "momentum",
			Label: "Momentum",
			Params: []StrategyParamSpec{
				{Key: "fastWindow", Label: "Fast Window", Unit: "ticks", Kind: "int", Step: 1, DefaultMin: 4, DefaultMax: 14},
				{Key: "slowWindow", Label: "Slow Window", Unit: "ticks", Kind: "int", Step: 1, DefaultMin: 20, DefaultMax: 65},
				{Key: "breakoutBps", Label: "Breakout", Unit: "bps", Kind: "float", Step: 1, DefaultMin: 8, DefaultMax: 45},
				{Key: "orderQty", Label: "Order Qty", Unit: "sh", Kind: "int", Step: 1, DefaultMin: 1, DefaultMax: 25},
				{Key: "cooldownTicks", Label: "Cooldown", Unit: "ticks", Kind: "int", Step: 1, DefaultMin: 3, DefaultMax: 15},
			},
		},
		func(ctx StrategyBuildContext) Strategy {
			fastWin := max(2, ctx.SampleInt("fastWindow", 4, 14))
			slowWin := max(fastWin+2, ctx.SampleInt("slowWindow", 20, 65))
			return NewMomentumStrategy(MomentumParams{
				FastWindow:   fastWin,
				SlowWindow:   slowWin,
				BreakoutBps:  ctx.SampleFloat("breakoutBps", 8.0, 45.0),
				OrderQty:     ctx.SampleAffordableOrderQty("orderQty", 1, 25),
				CooldownTick: max(uint64(1), ctx.SampleUint("cooldownTicks", 3, 15)),
				Seed:         ctx.RNG.Uint64(),
			})
		},
	)

	RegisterStrategy(
		StrategyDescriptor{
			Type:  "noise_trader",
			Label: "Noise Flow (Exogenous IOC)",
			Params: []StrategyParamSpec{
				{Key: "arrivalBps", Label: "Arrival Prob", Unit: "bps", Kind: "float", Step: 100, DefaultMin: 1000, DefaultMax: 2200},
				{Key: "orderQty", Label: "Order Qty", Unit: "sh", Kind: "int", Step: 1, DefaultMin: 1, DefaultMax: 6},
				{Key: "slippageBps", Label: "Max Slippage", Unit: "bps", Kind: "float", Step: 5, DefaultMin: 15, DefaultMax: 35},
			},
		},
		func(ctx StrategyBuildContext) Strategy {
			arrivalProb := clampFloat(ctx.SampleFloat("arrivalBps", 1000.0, 2200.0)/10_000.0, 0.01, 1.0)
			return NewNoiseTraderStrategy(NoiseTraderParams{
				ArrivalProb: arrivalProb,
				OrderQty:    ctx.SampleAffordableOrderQty("orderQty", 1, 6),
				SlippageBps: ctx.SampleFloat("slippageBps", 15.0, 35.0),
				Seed:        ctx.RNG.Uint64(),
			})
		},
	)
}

// DefaultSocietyCohorts returns a realistic multi-tier society with two-tier liquidity
// provision, exogenous noise flow, mean reversion, and momentum cohorts.
func DefaultSocietyCohorts() []CohortSpec {
	return []CohortSpec{
		{
			ID:               "grp-mm-hft",
			Name:             "HFT Market Makers (5L–10L)",
			StrategyType:     "market_maker",
			AgentCount:       12,
			MinCapitalRupees: 500_000,
			MaxCapitalRupees: 1_000_000,
			Params: map[string]ParamRange{
				"halfSpreadBps": {Min: 2.0, Max: 4.5},
				"invSkewBps":    {Min: 2.0, Max: 5.0},
				"orderQty":      {Min: 12, Max: 28},
				"maxInventory":  {Min: 400, Max: 800},
			},
		},
		{
			ID:               "grp-mm-deep",
			Name:             "Deep-Book Liquidity (15L–25L)",
			StrategyType:     "market_maker",
			AgentCount:       10,
			MinCapitalRupees: 1_500_000,
			MaxCapitalRupees: 2_500_000,
			Params: map[string]ParamRange{
				"halfSpreadBps": {Min: 10.0, Max: 26.0},
				"invSkewBps":    {Min: 1.0, Max: 3.0},
				"orderQty":      {Min: 45, Max: 110},
				"maxInventory":  {Min: 1000, Max: 2000},
			},
		},
		{
			ID:               "grp-1",
			Name:             "Mean Reversion (1.6K–16K)",
			StrategyType:     "mean_reversion",
			AgentCount:       80,
			MinCapitalRupees: 1_600,
			MaxCapitalRupees: 16_000,
			Params: map[string]ParamRange{
				"lookback":     {Min: 12, Max: 65},
				"deviationBps": {Min: 8, Max: 45},
				"orderQty":     {Min: 1, Max: 3},
			},
		},
		{
			ID:               "grp-2",
			Name:             "Momentum (20K–30K)",
			StrategyType:     "momentum",
			AgentCount:       70,
			MinCapitalRupees: 20_000,
			MaxCapitalRupees: 30_000,
			Params: map[string]ParamRange{
				"fastWindow":    {Min: 4, Max: 12},
				"slowWindow":    {Min: 18, Max: 55},
				"breakoutBps":   {Min: 8, Max: 38},
				"orderQty":      {Min: 1, Max: 5},
				"cooldownTicks": {Min: 3, Max: 12},
			},
		},
		{
			ID:               "grp-3",
			Name:             "Mean Reversion (16L–20L)",
			StrategyType:     "mean_reversion",
			AgentCount:       35,
			MinCapitalRupees: 1_600_000,
			MaxCapitalRupees: 2_000_000,
			Params: map[string]ParamRange{
				"lookback":     {Min: 20, Max: 90},
				"deviationBps": {Min: 12, Max: 60},
				"orderQty":     {Min: 5, Max: 40},
			},
		},
		{
			ID:               "grp-noise",
			Name:             "Noise Flow (10K–50K)",
			StrategyType:     "noise_trader",
			AgentCount:       25,
			MinCapitalRupees: 10_000,
			MaxCapitalRupees: 50_000,
			Params: map[string]ParamRange{
				"arrivalBps":  {Min: 1200, Max: 2000},
				"orderQty":    {Min: 1, Max: 5},
				"slippageBps": {Min: 15, Max: 30},
			},
		},
	}
}

// Population holds all spawned brokers across every cohort in the society.
type Population struct {
	Brokers     []*Broker
	CohortOrder []string
	byID        map[uint32]*Broker
}

func (p *Population) Get(id uint32) *Broker {
	if p == nil {
		return nil
	}
	return p.byID[id]
}

func rupeesToPaiseClamped(rupees float64) int64 {
	r := sanitizeFinite(rupees, 0)
	if r <= 0 {
		return 0
	}
	paiseF := math.Round(r * 100.0)
	if paiseF >= float64(MaxCapitalPaise) {
		return MaxCapitalPaise
	}
	return int64(paiseF)
}

func sampleInt64(rng *rand.Rand, lo, hi int64) int64 {
	if hi <= lo {
		return lo
	}
	span := uint64(hi - lo)
	if span == math.MaxUint64 {
		return lo + int64(rng.Uint64())
	}
	return lo + int64(rng.Uint64N(span+1))
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// SpawnSociety instantiates all cohorts in the Strategy Society, uniformly randomizing
// both starting capital and every strategy parameter within [Min, Max] per broker.
func SpawnSociety(
	p0Paise int64,
	cohorts []CohortSpec,
	numVenues uint8,
	seed uint64,
	customAlphas map[string]*CompiledCustomStrategy,
) (*Population, error) {
	if p0Paise <= 0 {
		p0Paise = 250_000
	}
	if numVenues == 0 {
		numVenues = 3
	}
	if len(cohorts) == 0 {
		cohorts = DefaultSocietyCohorts()
	}

	totalAgents := 0
	for _, c := range cohorts {
		if c.AgentCount > 0 {
			totalAgents += c.AgentCount
			if totalAgents > MaxSocietyAgents {
				return nil, fmt.Errorf("agents: total agent count exceeds max %d", MaxSocietyAgents)
			}
		}
	}

	pop := &Population{
		Brokers:     make([]*Broker, 0, totalAgents),
		CohortOrder: make([]string, 0, len(cohorts)),
		byID:        make(map[uint32]*Broker, totalAgents),
	}

	rng := rand.New(rand.NewPCG(seed, seed^0xA24BAED4963EE407))
	var nextID uint32 = 1
	seenNames := make(map[string]int, len(cohorts))

	for idx, spec := range cohorts {
		if spec.AgentCount <= 0 {
			continue
		}

		customVerID := strings.TrimSpace(spec.CustomVersionID)
		var compiledCustom *CompiledCustomStrategy
		var factory StrategyFactory

		if customVerID != "" {
			var ok bool
			compiledCustom, ok = customAlphas[customVerID]
			if !ok || compiledCustom == nil {
				return nil, fmt.Errorf("agents: custom strategy version %q not resolved", customVerID)
			}
		} else {
			var err error
			factory, err = getStrategyFactory(spec.StrategyType)
			if err != nil {
				return nil, err
			}
		}

		label := strings.TrimSpace(spec.Name)
		if label == "" {
			if compiledCustom != nil {
				label = compiledCustom.Definition.StrategyName
			} else {
				label = fmt.Sprintf("%s #%d", spec.StrategyType, idx+1)
			}
		}
		seenNames[label]++
		if seenNames[label] > 1 {
			label = fmt.Sprintf("%s (#%d)", label, seenNames[label])
		}
		pop.CohortOrder = append(pop.CohortOrder, label)

		minCapPaise := rupeesToPaiseClamped(spec.MinCapitalRupees)
		maxCapPaise := rupeesToPaiseClamped(spec.MaxCapitalRupees)
		if maxCapPaise < minCapPaise {
			minCapPaise, maxCapPaise = maxCapPaise, minCapPaise
		}

		for i := 0; i < spec.AgentCount; i++ {
			id := nextID
			nextID++

			cashPaise := sampleInt64(rng, minCapPaise, maxCapPaise)

			var strat Strategy
			if compiledCustom != nil {
				clamped := SampleAndClampParams(compiledCustom.Definition.ParamSchema, spec.Params, rng)
				strat = NewCustomDSLStrategy(compiledCustom, clamped, rng.Int64())
			} else {
				strat = factory(StrategyBuildContext{
					BrokerID:         id,
					NumVenues:        numVenues,
					InitialCashPaise: cashPaise,
					P0Paise:          p0Paise,
					ParamRanges:      spec.Params,
					RNG:              rng,
				})
			}

			b := NewBroker(id, label, cashPaise, 0, DefaultShortMarginBp, strat)
			pop.Brokers = append(pop.Brokers, b)
			pop.byID[id] = b
		}
	}

	return pop, nil
}
