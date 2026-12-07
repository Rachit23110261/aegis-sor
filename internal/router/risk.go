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
	ErrKillSwitchActive         = errors.New("risk: global kill switch is active")
	ErrInvalidOrderParams       = errors.New("risk: order qty and price must be > 0")
	ErrMaxOrderQtyExceeded      = errors.New("risk: order quantity exceeds single-order limit")
	ErrMaxNotionalExceeded      = errors.New("risk: order notional value exceeds limit")
	ErrMaxGrossExposureExceeded = errors.New("risk: projected gross exposure exceeds limit")
	ErrPriceCollarBreached      = errors.New("risk: limit price breaches NBBO fat-finger collar")
	ErrNoReferenceNBBO          = errors.New("risk: no valid two-sided NBBO for price collar check")
	ErrPositionLimitBreach      = errors.New("risk: net position exposure limit exceeded")
)

type RiskConfig struct {
	MaxOrderQty           uint64
	MaxOrderNotionalPaise int64 // single-order notional value limit in paise
	MaxGrossExposurePaise int64 // portfolio gross exposure limit in paise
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

// Reset clears all position trackers, counters, and the kill switch for a fresh session.
func (r *RiskEngine) Reset() {
	r.killSwitch.Store(false)
	r.netPosition.Store(0)
	r.pendingBuyQty.Store(0)
	r.pendingSellQty.Store(0)
	r.OrdersChecked.Store(0)
	r.OrdersRejected.Store(0)
}

func (r *RiskEngine) trackExposure() bool {
	return r.cfg.MaxNetPosition > 0 || r.cfg.MaxGrossExposurePaise > 0
}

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

	// 3. Fat-Finger Price Collar against Consolidated NBBO Mid-Price (overflow-safe)
	if r.cfg.PriceCollarBps > 0 {
		if nbbo.BestBid.Price <= 0 || nbbo.BestAsk.Price <= 0 {
			r.OrdersRejected.Add(1)
			return ErrNoReferenceNBBO
		}
		mid := nbbo.BestBid.Price + (nbbo.BestAsk.Price-nbbo.BestBid.Price)/2
		maxDeviation := (mid/10_000)*r.cfg.PriceCollarBps + ((mid%10_000)*r.cfg.PriceCollarBps)/10_000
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

	// 4. Atomic CAS Net Position & Portfolio Gross Exposure Reservation
	if r.trackExposure() {
		if qty > math.MaxInt64 {
			r.OrdersRejected.Add(1)
			return ErrPositionLimitBreach
		}
		q := int64(qty)
		maxGrossShares := int64(math.MaxInt64)
		if r.cfg.MaxGrossExposurePaise > 0 {
			maxGrossShares = r.cfg.MaxGrossExposurePaise / price
		}

		if side == protocol.SideBid {
			for {
				curPendingBuy := r.pendingBuyQty.Load()
				curNet := r.netPosition.Load()
				curPendingSell := r.pendingSellQty.Load()

				worstCaseLong := curNet + curPendingBuy + q
				if r.cfg.MaxNetPosition > 0 && worstCaseLong > r.cfg.MaxNetPosition {
					r.OrdersRejected.Add(1)
					return fmt.Errorf("%w: projected long %d > max %d", ErrPositionLimitBreach, worstCaseLong, r.cfg.MaxNetPosition)
				}

				if r.cfg.MaxGrossExposurePaise > 0 {
					worstCaseShort := curNet - curPendingSell
					maxAbsPos := maxAbs64(worstCaseLong, worstCaseShort)
					if maxAbsPos > maxGrossShares {
						r.OrdersRejected.Add(1)
						return fmt.Errorf("%w: projected exposure %d shares > max %d shares at price %d", ErrMaxGrossExposureExceeded, maxAbsPos, maxGrossShares, price)
					}
				}

				if r.pendingBuyQty.CompareAndSwap(curPendingBuy, curPendingBuy+q) {
					break
				}
			}
		} else {
			for {
				curPendingSell := r.pendingSellQty.Load()
				curNet := r.netPosition.Load()
				curPendingBuy := r.pendingBuyQty.Load()

				worstCaseShort := curNet - curPendingSell - q
				if r.cfg.MaxNetPosition > 0 && worstCaseShort < -r.cfg.MaxNetPosition {
					r.OrdersRejected.Add(1)
					return fmt.Errorf("%w: projected short %d < -max %d", ErrPositionLimitBreach, worstCaseShort, r.cfg.MaxNetPosition)
				}

				if r.cfg.MaxGrossExposurePaise > 0 {
					worstCaseLong := curNet + curPendingBuy
					maxAbsPos := maxAbs64(worstCaseLong, worstCaseShort)
					if maxAbsPos > maxGrossShares {
						r.OrdersRejected.Add(1)
						return fmt.Errorf("%w: projected exposure %d shares > max %d shares at price %d", ErrMaxGrossExposureExceeded, maxAbsPos, maxGrossShares, price)
					}
				}

				if r.pendingSellQty.CompareAndSwap(curPendingSell, curPendingSell+q) {
					break
				}
			}
		}
	}

	return nil
}

func (r *RiskEngine) ReleaseReservation(side uint8, qty uint64) {
	if !r.trackExposure() || qty == 0 || qty > math.MaxInt64 {
		return
	}
	q := int64(qty)
	if side == protocol.SideBid {
		subClamped(&r.pendingBuyQty, q)
	} else {
		subClamped(&r.pendingSellQty, q)
	}
}

// RecordFill uses fail-safe ordering: updates confirmed netPosition BEFORE releasing pendingQty
// so concurrent risk checks never temporarily under-count exposure.
func (r *RiskEngine) RecordFill(side uint8, filledQty uint64) {
	if filledQty == 0 || filledQty > math.MaxInt64 {
		return
	}
	q := int64(filledQty)

	if side == protocol.SideBid {
		r.netPosition.Add(q)
		if r.trackExposure() {
			subClamped(&r.pendingBuyQty, q)
		}
	} else {
		r.netPosition.Add(-q)
		if r.trackExposure() {
			subClamped(&r.pendingSellQty, q)
		}
	}
}

func subClamped(target *atomic.Int64, delta int64) {
	for {
		cur := target.Load()
		next := cur - delta
		if next < 0 {
			next = 0
		}
		if target.CompareAndSwap(cur, next) {
			return
		}
	}
}

func maxAbs64(a, b int64) int64 {
	if a < 0 {
		if a == math.MinInt64 {
			a = math.MaxInt64
		} else {
			a = -a
		}
	}
	if b < 0 {
		if b == math.MinInt64 {
			b = math.MaxInt64
		} else {
			b = -b
		}
	}
	if a > b {
		return a
	}
	return b
}
