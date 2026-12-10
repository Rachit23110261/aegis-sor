package agents

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"sort"
	"strings"
	"sync"

	"github.com/Rachit23110261/aegis-sor.git/internal/protocol"
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

const (
	maxDSLWindowSize      = 512
	defaultDSLWindowSize  = 128
	maxDSLCodeBytes       = 64 * 1024 // 64 KB max script size
	maxDSLIntentsPerTick  = 8
	maxDSLOrderQty        = uint64(10_000)
	maxCompileSteps       = 50_000
	maxTickExecutionSteps = 25_000
)

// DSLParamBound mirrors store.ParamSpec inside package agents to avoid import cycles.
type DSLParamBound struct {
	Key        string  `json:"key"`
	Label      string  `json:"label"`
	Unit       string  `json:"unit"`
	Kind       string  `json:"kind"` // "int" or "float"
	Step       float64 `json:"step"`
	DefaultMin float64 `json:"defaultMin"`
	DefaultMax float64 `json:"defaultMax"`
	AbsMin     float64 `json:"absMin"`
	AbsMax     float64 `json:"absMax"`
}

// DSLSource is the JSON envelope stored in strategy_versions.dsl_source.
type DSLSource struct {
	Language string `json:"language"` // "aegis-script"
	Code     string `json:"code"`
}

// CustomStrategyDefinition bundles a resolved strategy version for compilation.
type CustomStrategyDefinition struct {
	VersionID           string
	StrategyID          string
	StrategyName        string
	VersionNum          int
	DSLSource           json.RawMessage
	ParamSchema         []DSLParamBound
	IsLiquidityProvider bool
}
type CompiledCustomStrategy struct {
	Definition CustomStrategyDefinition
	Program    *starlark.Program
	MaxWindow  int

	faultMu   sync.Mutex
	lastFault error
}

// ============================================================================
// Per-Agent Rolling Ring Buffer (SMA, EMA, StdDev, ZScore, BookImbalance)
// ============================================================================

type AgentRingBuffer struct {
	cap   int
	count int
	head  int

	mid []float64
	imb []float64
}

// Add "sync" to imports

func (c *CompiledCustomStrategy) RecordFault(err error) {
	if c == nil || err == nil {
		return
	}
	c.faultMu.Lock()
	if c.lastFault == nil {
		c.lastFault = err
	}
	c.faultMu.Unlock()
}

func (c *CompiledCustomStrategy) LastFault() error {
	if c == nil {
		return nil
	}
	c.faultMu.Lock()
	defer c.faultMu.Unlock()
	return c.lastFault
}

func (c *CompiledCustomStrategy) ClearFault() {
	if c == nil {
		return
	}
	c.faultMu.Lock()
	c.lastFault = nil
	c.faultMu.Unlock()
}

func NewAgentRingBuffer(capacity int) *AgentRingBuffer {
	if capacity <= 0 {
		capacity = defaultDSLWindowSize
	}
	if capacity > maxDSLWindowSize {
		capacity = maxDSLWindowSize
	}
	return &AgentRingBuffer{
		cap: capacity,
		mid: make([]float64, capacity),
		imb: make([]float64, capacity),
	}
}

func (rb *AgentRingBuffer) Push(midRupees, bookImbalance float64) {
	if math.IsNaN(midRupees) || math.IsInf(midRupees, 0) || midRupees <= 0 {
		return
	}
	if math.IsNaN(bookImbalance) || math.IsInf(bookImbalance, 0) {
		bookImbalance = 0
	}
	if bookImbalance < -1.0 {
		bookImbalance = -1.0
	} else if bookImbalance > 1.0 {
		bookImbalance = 1.0
	}

	rb.mid[rb.head] = midRupees
	rb.imb[rb.head] = bookImbalance
	rb.head = (rb.head + 1) % rb.cap
	if rb.count < rb.cap {
		rb.count++
	}
}

func (rb *AgentRingBuffer) atBack(buf []float64, k int) float64 {
	idx := (rb.head - 1 - k) % rb.cap
	if idx < 0 {
		idx += rb.cap
	}
	return buf[idx]
}

func (rb *AgentRingBuffer) effectiveWindow(window int) int {
	if rb.count == 0 {
		return 0
	}
	if window <= 0 {
		return 1
	}
	if window > rb.count {
		return rb.count
	}
	return window
}

func (rb *AgentRingBuffer) SMA(window int) float64 {
	n := rb.effectiveWindow(window)
	if n == 0 {
		return 0
	}
	sum := 0.0
	for k := 0; k < n; k++ {
		sum += rb.atBack(rb.mid, k)
	}
	return sum / float64(n)
}

func (rb *AgentRingBuffer) EMA(window int) float64 {
	n := rb.effectiveWindow(window)
	if n == 0 {
		return 0
	}
	alpha := 2.0 / (float64(window) + 1.0)
	if alpha > 1.0 {
		alpha = 1.0
	}
	ema := rb.atBack(rb.mid, n-1)
	for k := n - 2; k >= 0; k-- {
		px := rb.atBack(rb.mid, k)
		ema = alpha*px + (1.0-alpha)*ema
	}
	return ema
}

func (rb *AgentRingBuffer) StdDev(window int) float64 {
	n := rb.effectiveWindow(window)
	if n < 2 {
		return 0
	}
	mean := rb.SMA(n)
	sumSq := 0.0
	for k := 0; k < n; k++ {
		diff := rb.atBack(rb.mid, k) - mean
		sumSq += diff * diff
	}
	return math.Sqrt(sumSq / float64(n))
}

func (rb *AgentRingBuffer) ZScore(window int) float64 {
	n := rb.effectiveWindow(window)
	if n < 2 {
		return 0
	}
	sd := rb.StdDev(n)
	if sd < 1e-9 {
		return 0
	}
	latest := rb.atBack(rb.mid, 0)
	return (latest - rb.SMA(n)) / sd
}

func (rb *AgentRingBuffer) BookImbalance(window int) float64 {
	n := rb.effectiveWindow(window)
	if n == 0 {
		return 0
	}
	sum := 0.0
	for k := 0; k < n; k++ {
		sum += rb.atBack(rb.imb, k)
	}
	return sum / float64(n)
}

func (rb *AgentRingBuffer) ReturnBps(window int) float64 {
	n := rb.effectiveWindow(window)
	if n < 2 {
		return 0
	}
	latest := rb.atBack(rb.mid, 0)
	past := rb.atBack(rb.mid, n-1)
	if past <= 0 {
		return 0
	}
	return ((latest - past) / past) * 10_000.0
}

// ============================================================================
// Starlark Sandbox Helpers & Builtins
// ============================================================================

func starlarkToFloat(v starlark.Value) (float64, error) {
	switch x := v.(type) {
	case starlark.Float:
		return float64(x), nil
	case starlark.Int:
		f := float64(x.Float())
		if math.IsInf(f, 0) {
			return 0, fmt.Errorf("integer out of float64 range")
		}
		return f, nil
	default:
		return 0, fmt.Errorf("expected number, got %s", v.Type())
	}
}

func starlarkFileOptions() *syntax.FileOptions {
	return &syntax.FileOptions{
		Set:             true,
		While:           true,
		TopLevelControl: true,
		GlobalReassign:  true,
	}
}

func mathBuiltins() starlark.StringDict {
	return starlark.StringDict{
		"abs": starlark.NewBuiltin("abs", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			var v starlark.Value
			if err := starlark.UnpackPositionalArgs("abs", args, kwargs, 1, &v); err != nil {
				return nil, err
			}
			f, err := starlarkToFloat(v)
			if err != nil {
				return nil, err
			}
			return starlark.Float(math.Abs(f)), nil
		}),
		"round": starlark.NewBuiltin("round", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			var v starlark.Value
			if err := starlark.UnpackPositionalArgs("round", args, kwargs, 1, &v); err != nil {
				return nil, err
			}
			f, err := starlarkToFloat(v)
			if err != nil {
				return nil, err
			}
			return starlark.Float(math.Round(f)), nil
		}),
		"floor": starlark.NewBuiltin("floor", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			var v starlark.Value
			if err := starlark.UnpackPositionalArgs("floor", args, kwargs, 1, &v); err != nil {
				return nil, err
			}
			f, err := starlarkToFloat(v)
			if err != nil {
				return nil, err
			}
			return starlark.MakeInt64(int64(math.Floor(f))), nil
		}),
		"ceil": starlark.NewBuiltin("ceil", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			var v starlark.Value
			if err := starlark.UnpackPositionalArgs("ceil", args, kwargs, 1, &v); err != nil {
				return nil, err
			}
			f, err := starlarkToFloat(v)
			if err != nil {
				return nil, err
			}
			return starlark.MakeInt64(int64(math.Ceil(f))), nil
		}),
		"sqrt": starlark.NewBuiltin("sqrt", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			var v starlark.Value
			if err := starlark.UnpackPositionalArgs("sqrt", args, kwargs, 1, &v); err != nil {
				return nil, err
			}
			f, err := starlarkToFloat(v)
			if err != nil {
				return nil, err
			}
			if f < 0 {
				return starlark.Float(0), nil
			}
			return starlark.Float(math.Sqrt(f)), nil
		}),
		"sign": starlark.NewBuiltin("sign", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			var v starlark.Value
			if err := starlark.UnpackPositionalArgs("sign", args, kwargs, 1, &v); err != nil {
				return nil, err
			}
			f, err := starlarkToFloat(v)
			if err != nil {
				return nil, err
			}
			if f > 0 {
				return starlark.Float(1), nil
			}
			if f < 0 {
				return starlark.Float(-1), nil
			}
			return starlark.Float(0), nil
		}),
		"clamp": starlark.NewBuiltin("clamp", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			var xv, lov, hiv starlark.Value
			if err := starlark.UnpackPositionalArgs("clamp", args, kwargs, 3, &xv, &lov, &hiv); err != nil {
				return nil, err
			}
			x, err := starlarkToFloat(xv)
			if err != nil {
				return nil, err
			}
			lo, err := starlarkToFloat(lov)
			if err != nil {
				return nil, err
			}
			hi, err := starlarkToFloat(hiv)
			if err != nil {
				return nil, err
			}
			if hi < lo {
				lo, hi = hi, lo
			}
			if x < lo {
				x = lo
			} else if x > hi {
				x = hi
			}
			return starlark.Float(x), nil
		}),
	}
}

func buildPredeclared(paramFn *starlark.Builtin, windowSink *int) starlark.StringDict {
	env := mathBuiltins()
	env["param"] = paramFn
	env["set_window"] = starlark.NewBuiltin("set_window", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		var w int
		if err := starlark.UnpackPositionalArgs("set_window", args, kwargs, 1, &w); err != nil {
			return nil, err
		}
		if windowSink != nil {
			if w < 1 {
				w = 1
			}
			if w > maxDSLWindowSize {
				w = maxDSLWindowSize
			}
			*windowSink = w
		}
		return starlark.None, nil
	})
	return env
}

// ============================================================================
// Compilation & Parameter Discovery
// ============================================================================

func extractScriptCode(raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "", fmt.Errorf("dsl: empty strategy source")
	}
	var env DSLSource
	if err := json.Unmarshal(raw, &env); err == nil && strings.TrimSpace(env.Code) != "" {
		return env.Code, nil
	}
	var plain string
	if err := json.Unmarshal(raw, &plain); err == nil && strings.TrimSpace(plain) != "" {
		return plain, nil
	}
	return "", fmt.Errorf("dsl: strategy source must contain non-empty 'code'")
}

// CompileCustomStrategy parses, compiles, and dry-runs top-level definitions of an AegisScript strategy,
// extracting any in-code param(...) declarations and verifying that on_tick(ctx) is defined.
func CompileCustomStrategy(def CustomStrategyDefinition) (*CompiledCustomStrategy, error) {
	code, err := extractScriptCode(def.DSLSource)
	if err != nil {
		return nil, err
	}
	if len(code) > maxDSLCodeBytes {
		return nil, fmt.Errorf("dsl: script exceeds maximum size of %d bytes", maxDSLCodeBytes)
	}

	discovered := make([]DSLParamBound, 0, 8)
	seenKeys := make(map[string]struct{})
	windowSize := defaultDSLWindowSize

	discoveryParamFn := starlark.NewBuiltin("param", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		var (
			key     string
			defMinV starlark.Value
			defMaxV starlark.Value
			absMinV starlark.Value
			absMaxV starlark.Value
			stepV   starlark.Value
			unit    string
			label   string
		)
		if err := starlark.UnpackArgs(
			"param", args, kwargs,
			"key", &key,
			"default_min", &defMinV,
			"default_max", &defMaxV,
			"abs_min?", &absMinV,
			"abs_max?", &absMaxV,
			"step?", &stepV,
			"unit?", &unit,
			"label?", &label,
		); err != nil {
			return nil, err
		}
		key = strings.TrimSpace(key)
		if key == "" {
			return nil, fmt.Errorf("param(): key cannot be empty")
		}

		defMin, err := starlarkToFloat(defMinV)
		if err != nil {
			return nil, fmt.Errorf("param(%q) default_min: %w", key, err)
		}
		defMax, err := starlarkToFloat(defMaxV)
		if err != nil {
			return nil, fmt.Errorf("param(%q) default_max: %w", key, err)
		}
		if defMax < defMin {
			defMin, defMax = defMax, defMin
		}

		absMin := defMin
		if absMinV != nil {
			if absMin, err = starlarkToFloat(absMinV); err != nil {
				return nil, fmt.Errorf("param(%q) abs_min: %w", key, err)
			}
		}
		absMax := defMax
		if absMaxV != nil {
			if absMax, err = starlarkToFloat(absMaxV); err != nil {
				return nil, fmt.Errorf("param(%q) abs_max: %w", key, err)
			}
		}
		if absMax < absMin {
			absMin, absMax = absMax, absMin
		}

		step := 0.0
		if stepV != nil {
			if step, err = starlarkToFloat(stepV); err != nil {
				return nil, fmt.Errorf("param(%q) step: %w", key, err)
			}
		}

		kind := "float"
		_, isMinInt := defMinV.(starlark.Int)
		_, isMaxInt := defMaxV.(starlark.Int)
		if isMinInt && isMaxInt && (step == 0 || step == math.Trunc(step)) {
			kind = "int"
			if step == 0 {
				step = 1
			}
		} else if step == 0 {
			step = 0.1
		}

		if label == "" {
			label = key
		}

		if _, dup := seenKeys[key]; !dup {
			seenKeys[key] = struct{}{}
			discovered = append(discovered, DSLParamBound{
				Key:        key,
				Label:      label,
				Unit:       unit,
				Kind:       kind,
				Step:       step,
				DefaultMin: defMin,
				DefaultMax: defMax,
				AbsMin:     absMin,
				AbsMax:     absMax,
			})
		}

		midVal := 0.5 * (defMin + defMax)
		if kind == "int" {
			return starlark.MakeInt64(int64(math.Round(midVal))), nil
		}
		return starlark.Float(midVal), nil
	})

	predeclared := buildPredeclared(discoveryParamFn, &windowSize)
	_, prog, err := starlark.SourceProgramOptions(starlarkFileOptions(), "strategy.star", code, predeclared.Has)
	if err != nil {
		return nil, fmt.Errorf("syntax error: %w", err)
	}

	thread := &starlark.Thread{Name: "compile-check"}
	thread.SetMaxExecutionSteps(maxCompileSteps)

	globals, err := prog.Init(thread, predeclared)
	if err != nil {
		if evalErr, ok := err.(*starlark.EvalError); ok {
			return nil, fmt.Errorf("compile error: %s", evalErr.Backtrace())
		}
		return nil, fmt.Errorf("compile error: %w", err)
	}

	onTickVal, ok := globals["on_tick"]
	if !ok {
		return nil, fmt.Errorf("strategy must define `def on_tick(ctx):`")
	}
	if _, callable := onTickVal.(starlark.Callable); !callable {
		return nil, fmt.Errorf("`on_tick` must be a function `def on_tick(ctx):`")
	}

	// Merge any explicit ParamSchema bounds over discovered defaults so hard AbsMin/AbsMax clamps always win
	if len(def.ParamSchema) == 0 {
		def.ParamSchema = discovered
	} else {
		explicitByKey := make(map[string]DSLParamBound, len(def.ParamSchema))
		for _, p := range def.ParamSchema {
			explicitByKey[p.Key] = p
		}
		merged := make([]DSLParamBound, 0, len(discovered)+len(def.ParamSchema))
		for _, d := range discovered {
			if exp, exists := explicitByKey[d.Key]; exists {
				merged = append(merged, exp)
				delete(explicitByKey, d.Key)
			} else {
				merged = append(merged, d)
			}
		}
		for _, rem := range explicitByKey {
			merged = append(merged, rem)
		}
		def.ParamSchema = merged
	}

	return &CompiledCustomStrategy{
		Definition: def,
		Program:    prog,
		MaxWindow:  windowSize,
	}, nil
}

// SampleAndClampParams draws agent-specific parameter values within the cohort's [Min, Max] range
// while strictly enforcing [AbsMin, AbsMax] safety clamps.
func SampleAndClampParams(
	schema []DSLParamBound,
	requested map[string]ParamRange,
	rng *rand.Rand,
) map[string]float64 {
	out := make(map[string]float64, len(schema))
	for _, spec := range schema {
		lo := spec.DefaultMin
		hi := spec.DefaultMax
		if reqRange, ok := requested[spec.Key]; ok {
			lo = reqRange.Min
			hi = reqRange.Max
		}

		lo = sanitizeFinite(lo, spec.DefaultMin)
		hi = sanitizeFinite(hi, spec.DefaultMax)

		if lo < spec.AbsMin {
			lo = spec.AbsMin
		}
		if lo > spec.AbsMax {
			lo = spec.AbsMax
		}
		if hi < spec.AbsMin {
			hi = spec.AbsMin
		}
		if hi > spec.AbsMax {
			hi = spec.AbsMax
		}
		if hi < lo {
			hi = lo
		}

		val := lo
		if hi > lo {
			val = lo + rng.Float64()*(hi-lo)
		}

		if spec.Step > 0 {
			steps := math.Round((val - spec.AbsMin) / spec.Step)
			val = spec.AbsMin + steps*spec.Step
		}
		if val < spec.AbsMin {
			val = spec.AbsMin
		}
		if val > spec.AbsMax {
			val = spec.AbsMax
		}
		if spec.Kind == "int" {
			val = math.Round(val)
		}

		out[spec.Key] = val
	}
	return out
}

// ============================================================================
// Starlark `ctx` Object Exposed to `on_tick(ctx)`
// ============================================================================

type dslTickContext struct {
	rb          *AgentRingBuffer
	venueCursor uint8
	intents     []OrderIntent
	meter       *TickGasMeter
	tick        uint64
	midPaise    int64
	mid         float64
	bestBid     float64
	bestAsk     float64
	spread      float64
	spreadBps   float64
	refP0       float64
	imbalance   float64
	numVenues   uint8

	inventory int64
	cash      float64
	pnl       float64
	randVal   float64

	methods map[string]*starlark.Builtin
}

func newDSLTickContext(rb *AgentRingBuffer) *dslTickContext {
	c := &dslTickContext{
		rb:      rb,
		intents: make([]OrderIntent, 0, maxDSLIntentsPerTick),
	}
	c.methods = map[string]*starlark.Builtin{
		"sma":            c.makeWindowBuiltin("sma", rb.SMA),
		"ema":            c.makeWindowBuiltin("ema", rb.EMA),
		"stddev":         c.makeWindowBuiltin("stddev", rb.StdDev),
		"zscore":         c.makeWindowBuiltin("zscore", rb.ZScore),
		"book_imbalance": c.makeWindowBuiltin("book_imbalance", rb.BookImbalance),
		"ret_bps":        c.makeWindowBuiltin("ret_bps", rb.ReturnBps),
		"buy_limit":      c.makeLimitBuiltin("buy_limit", protocol.SideBuy),
		"sell_limit":     c.makeLimitBuiltin("sell_limit", protocol.SideSell),
		"buy_market":     c.makeMarketBuiltin("buy_market", protocol.SideBuy),
		"sell_market":    c.makeMarketBuiltin("sell_market", protocol.SideSell),
		"quote_both":     c.makeQuoteBothBuiltin(),
	}
	return c
}

func (c *dslTickContext) String() string        { return "<AegisTickContext>" }
func (c *dslTickContext) Type() string          { return "TickContext" }
func (c *dslTickContext) Freeze()               {}
func (c *dslTickContext) Truth() starlark.Bool  { return starlark.True }
func (c *dslTickContext) Hash() (uint32, error) { return 0, fmt.Errorf("unhashable type: TickContext") }

func (c *dslTickContext) AttrNames() []string {
	names := []string{
		"tick", "mid", "best_bid", "best_ask", "spread", "spread_bps",
		"ref_p0", "imbalance", "num_venues", "inventory", "cash", "pnl", "rand",
	}
	for k := range c.methods {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

func (c *dslTickContext) Attr(name string) (starlark.Value, error) {
	switch name {
	case "tick":
		return starlark.MakeInt64(int64(c.tick)), nil
	case "mid":
		return starlark.Float(c.mid), nil
	case "best_bid":
		return starlark.Float(c.bestBid), nil
	case "best_ask":
		return starlark.Float(c.bestAsk), nil
	case "spread":
		return starlark.Float(c.spread), nil
	case "spread_bps":
		return starlark.Float(c.spreadBps), nil
	case "ref_p0":
		return starlark.Float(c.refP0), nil
	case "imbalance":
		return starlark.Float(c.imbalance), nil
	case "num_venues":
		return starlark.MakeInt64(int64(c.numVenues)), nil
	case "inventory":
		return starlark.MakeInt64(c.inventory), nil
	case "cash":
		return starlark.Float(c.cash), nil
	case "pnl":
		return starlark.Float(c.pnl), nil
	case "rand":
		return starlark.Float(c.randVal), nil
	}
	if fn, ok := c.methods[name]; ok {
		return fn, nil
	}
	return nil, nil
}

func (c *dslTickContext) makeWindowBuiltin(name string, fn func(int) float64) *starlark.Builtin {
	return starlark.NewBuiltin(name, func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		var window int
		if err := starlark.UnpackArgs(name, args, kwargs, "window", &window); err != nil {
			return nil, err
		}
		return starlark.Float(fn(window)), nil
	})
}

func (c *dslTickContext) clampLimitPrice(offsetBps float64) int64 {
	if math.IsNaN(offsetBps) || math.IsInf(offsetBps, 0) {
		offsetBps = 0
	}
	if offsetBps < -1500 {
		offsetBps = -1500
	} else if offsetBps > 1500 {
		offsetBps = 1500
	}
	px := float64(c.midPaise) * (1.0 + offsetBps/10_000.0)
	p := int64(math.Round(px))
	if p < 1 {
		p = 1
	}
	return p
}

func (c *dslTickContext) emitRouted(side, orderType uint8, limitPrice int64, qty uint64, routing string) {
	if qty == 0 || len(c.intents) >= maxDSLIntentsPerTick {
		return
	}
	if qty > maxDSLOrderQty {
		qty = maxDSLOrderQty
	}

	switch strings.ToUpper(strings.TrimSpace(routing)) {
	case "", "SOR":
		c.intents = append(c.intents, OrderIntent{
			VenueID:    0,
			Side:       side,
			OrderType:  orderType,
			LimitPrice: limitPrice,
			Qty:        qty,
		})
	case "PASSIVE_ALL_VENUES":
		nv := max(uint8(1), c.numVenues)
		for v := uint8(1); v <= nv && len(c.intents) < maxDSLIntentsPerTick; v++ {
			c.intents = append(c.intents, OrderIntent{
				VenueID:    v,
				Side:       side,
				OrderType:  protocol.OrderLimit,
				LimitPrice: limitPrice,
				Qty:        qty,
			})
		}
	case "PASSIVE_ROTATE":
		nv := max(uint8(1), c.numVenues)
		c.venueCursor = (c.venueCursor % nv) + 1
		c.intents = append(c.intents, OrderIntent{
			VenueID:    c.venueCursor,
			Side:       side,
			OrderType:  protocol.OrderLimit,
			LimitPrice: limitPrice,
			Qty:        qty,
		})
	}
}

func (c *dslTickContext) makeLimitBuiltin(name string, side uint8) *starlark.Builtin {
	return starlark.NewBuiltin(name, func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		var (
			offsetV starlark.Value = starlark.Float(0)
			qtyV    starlark.Value = starlark.MakeInt(1)
			routing string         = "SOR"
		)
		if err := starlark.UnpackArgs(name, args, kwargs, "offset_bps?", &offsetV, "qty?", &qtyV, "routing?", &routing); err != nil {
			return nil, err
		}
		offsetBps, err := starlarkToFloat(offsetV)
		if err != nil {
			return nil, err
		}
		qtyF, err := starlarkToFloat(qtyV)
		if err != nil {
			return nil, err
		}
		if qtyF >= 1 {
			c.meter.ChargeOrder()
			c.emitRouted(side, protocol.OrderLimit, c.clampLimitPrice(offsetBps), uint64(math.Round(qtyF)), routing)
		}
		return starlark.None, nil
	})
}

func (c *dslTickContext) makeMarketBuiltin(name string, side uint8) *starlark.Builtin {
	return starlark.NewBuiltin(name, func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		var (
			qtyV  starlark.Value = starlark.MakeInt(1)
			slipV starlark.Value = starlark.Float(50.0)
		)
		if err := starlark.UnpackArgs(name, args, kwargs, "qty?", &qtyV, "max_slippage_bps?", &slipV); err != nil {
			return nil, err
		}
		qtyF, err := starlarkToFloat(qtyV)
		if err != nil {
			return nil, err
		}
		slipBps, err := starlarkToFloat(slipV)
		if err != nil {
			return nil, err
		}
		slipBps = math.Abs(slipBps)
		if side == protocol.SideSell {
			slipBps = -slipBps
		}
		if qtyF >= 1 {
			c.meter.ChargeOrder()
			c.emitRouted(side, protocol.OrderMarket, c.clampLimitPrice(slipBps), uint64(math.Round(qtyF)), "SOR")
		}
		return starlark.None, nil
	})
}

func (c *dslTickContext) makeQuoteBothBuiltin() *starlark.Builtin {
	return starlark.NewBuiltin("quote_both", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		var (
			halfSpreadV starlark.Value = starlark.Float(5.0)
			qtyV        starlark.Value = starlark.MakeInt(10)
			routing     string         = "PASSIVE_ALL_VENUES"
		)
		if err := starlark.UnpackArgs("quote_both", args, kwargs, "half_spread_bps?", &halfSpreadV, "qty?", &qtyV, "routing?", &routing); err != nil {
			return nil, err
		}
		hs, err := starlarkToFloat(halfSpreadV)
		if err != nil {
			return nil, err
		}
		hs = math.Max(1.0, math.Abs(hs))
		qtyF, err := starlarkToFloat(qtyV)
		if err != nil {
			return nil, err
		}
		if qtyF >= 1 {
			c.meter.ChargeOrder()
			c.meter.ChargeOrder()
			q := uint64(math.Round(qtyF))
			c.emitRouted(protocol.SideBuy, protocol.OrderLimit, c.clampLimitPrice(-hs), q, routing)
			c.emitRouted(protocol.SideSell, protocol.OrderLimit, c.clampLimitPrice(+hs), q, routing)
		}
		return starlark.None, nil
	})
}

// ============================================================================
// Per-Agent Custom Strategy Instance (Implements Strategy)
// ============================================================================

type CustomDSLStrategy struct {
	compiled *CompiledCustomStrategy
	rb       *AgentRingBuffer
	rng      *rand.Rand
	thread   *starlark.Thread
	onTickFn starlark.Callable
	ctx      *dslTickContext
}

func NewCustomDSLStrategy(
	compiled *CompiledCustomStrategy,
	clampedParams map[string]float64,
	agentSeed int64,
) *CustomDSLStrategy {
	rb := NewAgentRingBuffer(compiled.MaxWindow)
	seed := uint64(agentSeed)

	schemaByKey := make(map[string]DSLParamBound, len(compiled.Definition.ParamSchema))
	for _, spec := range compiled.Definition.ParamSchema {
		schemaByKey[spec.Key] = spec
	}

	agentParamFn := starlark.NewBuiltin("param", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		var (
			key     string
			defMinV starlark.Value
			defMaxV starlark.Value
			absMinV starlark.Value
			absMaxV starlark.Value
			stepV   starlark.Value
			unit    string
			label   string
		)
		if err := starlark.UnpackArgs(
			"param", args, kwargs,
			"key", &key,
			"default_min", &defMinV,
			"default_max", &defMaxV,
			"abs_min?", &absMinV,
			"abs_max?", &absMaxV,
			"step?", &stepV,
			"unit?", &unit,
			"label?", &label,
		); err != nil {
			return nil, err
		}
		val, ok := clampedParams[key]
		if !ok {
			val, _ = starlarkToFloat(defMinV)
		}
		if spec, hasSpec := schemaByKey[key]; hasSpec && spec.Kind == "int" {
			return starlark.MakeInt64(int64(math.Round(val))), nil
		}
		return starlark.Float(val), nil
	})

	predeclared := buildPredeclared(agentParamFn, nil)
	thread := &starlark.Thread{Name: "agent-vm"}
	thread.SetMaxExecutionSteps(maxCompileSteps)

	globals, err := compiled.Program.Init(thread, predeclared)
	var onTickFn starlark.Callable
	if err == nil {
		onTickFn, _ = globals["on_tick"].(starlark.Callable)
	}

	return &CustomDSLStrategy{
		compiled: compiled,
		rb:       rb,
		rng:      rand.New(rand.NewPCG(seed, seed^0x9E3779B97F4A7C15)),
		thread:   thread,
		onTickFn: onTickFn,
		ctx:      newDSLTickContext(rb),
	}
}

func (s *CustomDSLStrategy) Name() string {
	return s.compiled.Definition.StrategyName
}

func (s *CustomDSLStrategy) OnTick(b *Broker, snap MarketSnapshot) []OrderIntent {
	if s.onTickFn == nil {
		return nil
	}

	midPaise := snap.MidPrice
	if midPaise <= 0 {
		midPaise = snap.ReferencePrice
	}
	if midPaise <= 0 {
		return nil
	}

	midRupees := float64(midPaise) / 100.0
	bidRupees := float64(snap.BestBid) / 100.0
	askRupees := float64(snap.BestAsk) / 100.0
	spreadRupees := 0.0
	spreadBps := 0.0
	if snap.BestBid > 0 && snap.BestAsk > 0 && snap.BestAsk >= snap.BestBid {
		spreadRupees = askRupees - bidRupees
		spreadBps = (spreadRupees / midRupees) * 10_000.0
	}

	imbalance := 0.0
	if snap.BestBid > 0 && snap.BestAsk > 0 {
		distBid := midRupees - bidRupees
		distAsk := askRupees - midRupees
		denom := distBid + distAsk
		if denom > 1e-9 {
			imbalance = (distAsk - distBid) / denom
		}
	}

	s.rb.Push(midRupees, imbalance)

	brokerSnap := b.Snapshot(midPaise, snap.ReferencePrice)

	s.ctx.intents = s.ctx.intents[:0]
	s.ctx.tick = snap.TickNum
	s.ctx.midPaise = midPaise
	s.ctx.mid = midRupees
	s.ctx.bestBid = bidRupees
	s.ctx.bestAsk = askRupees
	s.ctx.spread = spreadRupees
	s.ctx.spreadBps = spreadBps
	s.ctx.refP0 = float64(snap.ReferencePrice) / 100.0
	s.ctx.imbalance = imbalance
	s.ctx.numVenues = snap.NumVenues
	s.ctx.inventory = brokerSnap.Inventory
	s.ctx.cash = float64(brokerSnap.CashPaise) / 100.0
	s.ctx.pnl = float64(brokerSnap.PnLPaise) / 100.0
	s.ctx.randVal = s.rng.Float64()

	s.thread.SetMaxExecutionSteps(maxTickExecutionSteps)
	intents, sandboxErr := RunSandboxedTick(
		maxTickExecutionSteps,
		maxDSLIntentsPerTick,
		func(meter *TickGasMeter) []OrderIntent {
			s.ctx.meter = meter
			defer func() { s.ctx.meter = nil }()

			s.thread.SetMaxExecutionSteps(maxTickExecutionSteps)
			if _, err := starlark.Call(s.thread, s.onTickFn, starlark.Tuple{s.ctx}, nil); err != nil {
				if strings.Contains(err.Error(), "too many steps") {
					s.compiled.RecordFault(fmt.Errorf("%w: %v", ErrGasLimitExceeded, err))
				} else {
					s.compiled.RecordFault(fmt.Errorf("aegis-script runtime error at tick %d: %w", snap.TickNum, err))
				}
				return nil
			}

			if len(s.ctx.intents) == 0 {
				return nil
			}
			out := make([]OrderIntent, len(s.ctx.intents))
			copy(out, s.ctx.intents)
			return out
		},
	)
	if sandboxErr != nil {
		s.compiled.RecordFault(fmt.Errorf("tick %d sandbox violation: %w", snap.TickNum, sandboxErr))
		return nil
	}
	return intents
}
