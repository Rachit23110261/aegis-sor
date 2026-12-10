package agents

import (
	"errors"
	"fmt"
)

const (
	DefaultMaxInstructionsPerTick = 10_000
	DefaultMaxOrdersPerTick       = 5
)

var (
	ErrGasLimitExceeded      = errors.New("aegis-script: exceeded per-tick instruction gas limit (10,000 ops)")
	ErrOrderThrottleExceeded = errors.New("aegis-script: exceeded per-tick order emission limit (5 orders/tick)")
)

// TickGasMeter enforces deterministic CPU and order-rate limits on user DSL strategies.
type TickGasMeter struct {
	opsUsed      int
	maxOps       int
	ordersPlaced int
	maxOrders    int
}

func NewTickGasMeter(maxOps, maxOrders int) *TickGasMeter {
	if maxOps <= 0 {
		maxOps = DefaultMaxInstructionsPerTick
	}
	if maxOrders <= 0 {
		maxOrders = DefaultMaxOrdersPerTick
	}
	return &TickGasMeter{
		maxOps:    maxOps,
		maxOrders: maxOrders,
	}
}

// ChargeOp consumes instruction gas on every AST/VM statement and loop iteration.
// Panics with ErrGasLimitExceeded when exhausted (recovered at the strategy sandbox boundary).
func (m *TickGasMeter) ChargeOp(cost int) {
	if m == nil {
		return
	}
	m.opsUsed += cost
	if m.opsUsed > m.maxOps {
		panic(ErrGasLimitExceeded)
	}
}

// ChargeOrder enforces the per-tick child order cap.
func (m *TickGasMeter) ChargeOrder() {
	if m == nil {
		return
	}
	m.ordersPlaced++
	if m.ordersPlaced > m.maxOrders {
		panic(ErrOrderThrottleExceeded)
	}
}

// RunSandboxedTick executes fn under a strict gas + order meter and recovers sandbox faults.
func RunSandboxedTick(
	maxOps int,
	maxOrders int,
	fn func(meter *TickGasMeter) []OrderIntent,
) (intents []OrderIntent, sandboxErr error) {
	meter := NewTickGasMeter(maxOps, maxOrders)
	defer func() {
		if r := recover(); r != nil {
			intents = nil
			if err, ok := r.(error); ok {
				sandboxErr = err
			} else {
				sandboxErr = fmt.Errorf("aegis-script runtime fault: %v", r)
			}
		}
	}()
	return fn(meter), nil
}
