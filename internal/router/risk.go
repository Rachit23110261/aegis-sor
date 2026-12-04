package router

import (
	"errors"
	"fmt"
	"math"
	"sync/atomic"

	"github.com/Rachit23110261/aegis-sor.git/internal/orderbook"
	"github.com/Rachit23110261/aegis-sor.git/internal/protocol"
)

var (
	ErrKillSwitchActive    = errors.New("risk: global kill switch is active")
	ErrInvalidOrderParams  = errors.New("risk: order qty and price must be > 0")
	ErrMaxOrderQtyExceeded = errors.New("risk: order quantity exceeds single-order limit")
	ErrMaxNotionalExceeded = errors.New("risk: order notional value exceeds limit")
	ErrPriceCollarBreached = errors.New("risk: limit price breaches NBBO fat-finger collar")
	ErrNoReferenceNBBO     = errors.New("risk: no valid two-sided NBBO for price collar check")
	ErrPositionLimitBreach = errors.New("risk: net position exposure limit exceeded")
)

type RiskConfig struct {
	MaxOrderQty           uint64
	MaxOrderNotionalPaise int64 // single-order notional value limit in paise
	MaxGrossExposurePaise int64 // gross exposure limit in paise (long + short)
	MaxNetPosition        int64
	PriceCollarBps        int64
}

type RiskEngine struct {
	cfg            RiskConfig
	netPosition    atomic.Int64
	pendingBuyQty  atomic.Int64
	pendingSellQty atomic.Int64
	killSwitch     atomic.Bool
	OrdersChecked  atomic.Uint64
	OrdersRejected atomic.Uint64
}

func NewRiskEngine(cfg RiskConfig) *RiskEngine {
	return &RiskEngine{cfg: cfg}
}

func (r *RiskEngine) TriggerKillSwitch()       { r.killSwitch.Store(true) }
func (r *RiskEngine) ResetKillSwitch()         { r.killSwitch.Store(false) }
func (r *RiskEngine) NetPosition() int64       { return r.netPosition.Load() }
func (r *RiskEngine) IsKillSwitchActive() bool { return r.killSwitch.Load() }
func (r *RiskEngine) ValidateAndReserve(side uint8, price int64, qty uint64, nbbo orderbook.NBBO) error {
	r.OrdersChecked.Add(1)

	if r.killSwitch.Load() {
		r.OrdersRejected.Add(1)
		return ErrKillSwitchActive
	}

	if qty == 0 || price <= 0 || (side != protocol.SideBid && side != protocol.SideAsk) {
		r.OrdersRejected.Add(1)
		return ErrInvalidOrderParams
	}

	// 1. Single-Order Size Check
	if r.cfg.MaxOrderQty > 0 && qty > r.cfg.MaxOrderQty {
		r.OrdersRejected.Add(1)
		return fmt.Errorf("%w: got %d, max %d", ErrMaxOrderQtyExceeded, qty, r.cfg.MaxOrderQty)
	}

	// 2. Single-Order Notional Value Check (overflow-safe)
	if r.cfg.MaxOrderNotionalPaise > 0 {
		if qty > math.MaxInt64 || int64(qty) > r.cfg.MaxOrderNotionalPaise/price {
			r.OrdersRejected.Add(1)
			return fmt.Errorf("%w: exceeds max %d paise", ErrMaxNotionalExceeded, r.cfg.MaxOrderNotionalPaise)
		}
	}
	if r.cfg.MaxGrossExposurePaise > 0 {
		if qty > math.MaxInt64 || int64(qty) > r.cfg.MaxGrossExposurePaise/price {
			r.OrdersRejected.Add(1)
			return fmt.Errorf("%w: exceeds max %d paise", ErrMaxNotionalExceeded, r.cfg.MaxGrossExposurePaise)
		}
	}

	// 3. Fat-Finger Price Collar against Consolidated NBBO Mid-Price
	if r.cfg.PriceCollarBps > 0 {
		if nbbo.BestBid.Price <= 0 || nbbo.BestAsk.Price <= 0 {
			r.OrdersRejected.Add(1)
			return ErrNoReferenceNBBO
		}
		mid := (nbbo.BestBid.Price + nbbo.BestAsk.Price) / 2
		maxDeviation := (mid * r.cfg.PriceCollarBps) / 10_000
		if maxDeviation < 1 {
			maxDeviation = 1
		}

		if side == protocol.SideBid && price > mid+maxDeviation {
			r.OrdersRejected.Add(1)
			return fmt.Errorf("%w: buy limit %d > max allowed %d (mid %d)", ErrPriceCollarBreached, price, mid+maxDeviation, mid)
		}
		if side == protocol.SideAsk && price < mid-maxDeviation {
			r.OrdersRejected.Add(1)
			return fmt.Errorf("%w: sell limit %d < min allowed %d (mid %d)", ErrPriceCollarBreached, price, mid-maxDeviation, mid)
		}
	}

	// 4. Lock-Free CAS Position & Exposure Reservation (replaces Add + rollback)
	// however, this is a "soft" limit: if the order is rejected by the exchange,
	//  the pendingQty will be released and the netPosition will not change.

	if r.cfg.MaxNetPosition > 0 {
		if qty > math.MaxInt64 {
			r.OrdersRejected.Add(1)
			return ErrPositionLimitBreach
		}
		q := int64(qty)

		if side == protocol.SideBid {
			for {
				curPending := r.pendingBuyQty.Load()
				worstCaseLong := r.netPosition.Load() + curPending + q
				if worstCaseLong > r.cfg.MaxNetPosition {
					r.OrdersRejected.Add(1)
					return fmt.Errorf("%w: projected long %d > max %d", ErrPositionLimitBreach, worstCaseLong, r.cfg.MaxNetPosition)
				}
				if r.pendingBuyQty.CompareAndSwap(curPending, curPending+q) {
					break
				}
			}
		} else {
			for {
				curPending := r.pendingSellQty.Load()
				worstCaseShort := r.netPosition.Load() - curPending - q
				if worstCaseShort < -r.cfg.MaxNetPosition {
					r.OrdersRejected.Add(1)
					return fmt.Errorf("%w: projected short %d < -max %d", ErrPositionLimitBreach, worstCaseShort, r.cfg.MaxNetPosition)
				}
				if r.pendingSellQty.CompareAndSwap(curPending, curPending+q) {
					break
				}
			}
		}
	}

	return nil
}

func (r *RiskEngine) ReleaseReservation(side uint8, qty uint64) {
	if r.cfg.MaxNetPosition <= 0 || qty == 0 {
		return
	}
	if side == protocol.SideBid {
		r.pendingBuyQty.Add(-int64(qty))
	} else {
		r.pendingSellQty.Add(-int64(qty))
	}
}

// RecordFill uses fail-safe ordering: updates confirmed netPosition BEFORE releasing pendingQty
// so concurrent risk checks never temporarily under-count exposure.
func (r *RiskEngine) RecordFill(side uint8, filledQty uint64) {
	// 1. If filledQty is zero, do nothing
	if filledQty == 0 {
		return
	}
	// q is always positive, so we can safely cast to int64
	// what if q > maxint 64? then we have a problem,
	//  but that should never happen in practice
	q := int64(filledQty)

	if side == protocol.SideBid {
		r.netPosition.Add(q)
		if r.cfg.MaxNetPosition > 0 {
			r.pendingBuyQty.Add(-q)
		}
	} else {
		r.netPosition.Add(-q)
		if r.cfg.MaxNetPosition > 0 {
			r.pendingSellQty.Add(-q)
		}
	}
}
