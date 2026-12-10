package router

import (
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Rachit23110261/aegis-sor.git/internal/orderbook"
	"github.com/Rachit23110261/aegis-sor.git/internal/protocol"
)

var (
	ErrNoLiquidity = errors.New("sor: no executable liquidity at or better than limit price")
)

const (
	// Disjoint ID namespace from passive broker orders (which start at 10_000_000)
	childOrderIDOffset uint64 = 1_000_000_000_000
	// Fallback TTL to expire unacknowledged in-flight reservations if a UDP packet is lost
	inflightLiquidityTTLNs int64 = int64(250 * time.Millisecond)
	// TTL for arrival-mid TCA tracking entries
	arrivalMidTTLNs int64 = int64(5 * time.Second)
)

// ParentOrder represents an incoming trading intent from an algorithm or strategy.
type ParentOrder struct {
	ClientOrderID uint64
	Side          uint8  // protocol.SideBid (Buy) or protocol.SideAsk (Sell)
	LimitPrice    int64  // In paise
	Qty           uint64 // Target shares/contracts
}

// ChildOrder represents a sliced order routed to a specific exchange venue.
type ChildOrder struct {
	ParentID    uint64
	ChildID     uint64
	VenueID     uint8
	Side        uint8
	Price       int64  // Target level price (in paise)
	Qty         uint64 // Sliced quantity for this venue
	TimestampNs int64
}

// OrderDispatcher sends sliced child orders to downstream venue gateways (UDP/TCP/C++ engine).
type OrderDispatcher interface {
	Dispatch(order ChildOrder) error
}

type liquidityKey struct {
	venueID uint8
	side    uint8
	price   int64
}

type inflightReservation struct {
	qty         uint64
	updatedAtNs int64
}

type childArrivalMeta struct {
	arrivalMid  int64
	targetPrice int64
	createdAtNs int64
}

// SmartOrderRouter validates parent orders through RiskEngine, sweeps ConsolidatedBook,
// slices liquidity across venues, and dispatches child orders.
type SmartOrderRouter struct {
	book       *orderbook.ConsolidatedBook
	risk       *RiskEngine
	dispatcher OrderDispatcher
	nextChild  atomic.Uint64

	inflightMu        sync.Mutex
	inflightLiquidity map[liquidityKey]inflightReservation
	childArrivals     map[uint64]childArrivalMeta

	ParentOrdersRouted    atomic.Uint64
	ChildOrdersSent       atomic.Uint64
	requestedQty          atomic.Uint64
	filledQty             atomic.Uint64
	weightedSlipBpsQtySum atomic.Int64 // sum(savedBps * 100 * filledQty)
	slipWeightedQty       atomic.Uint64
}

func NewSmartOrderRouter(book *orderbook.ConsolidatedBook, risk *RiskEngine, dispatcher OrderDispatcher) *SmartOrderRouter {
	sor := &SmartOrderRouter{
		book:              book,
		risk:              risk,
		dispatcher:        dispatcher,
		inflightLiquidity: make(map[liquidityKey]inflightReservation, 256),
		childArrivals:     make(map[uint64]childArrivalMeta, 1024),
	}
	sor.nextChild.Store(childOrderIDOffset)
	return sor
}

// ExecutionStats returns parent/child routing counts, executed share volume,
// fill rate %, and volume-weighted arrival-mid price improvement (bps).
func (sor *SmartOrderRouter) ExecutionStats() (parents, slices, execVol uint64, fillRatePct, slippageSavedBps float64) {
	parents = sor.ParentOrdersRouted.Load()
	slices = sor.ChildOrdersSent.Load()
	execVol = sor.filledQty.Load()

	if req := sor.requestedQty.Load(); req > 0 {
		fillRatePct = math.Min(100.0, (float64(execVol)/float64(req))*100.0)
	}
	if wQty := sor.slipWeightedQty.Load(); wQty > 0 {
		slippageSavedBps = (float64(sor.weightedSlipBpsQtySum.Load()) / 100.0) / float64(wQty)
	}
	return parents, slices, execVol, fillRatePct, slippageSavedBps
}

// RouteOrder validates a parent order, sweeps the consolidated L2 book across live venues,
// slices the order by price-size priority, and dispatches child orders.
// Returns the slice of dispatched ChildOrders and any unfilled remainder quantity.
func (sor *SmartOrderRouter) RouteOrder(parent ParentOrder) ([]ChildOrder, uint64, error) {
	nbbo := sor.book.GetNBBO()

	var arrivalMid int64
	if nbbo.BestBid.Price > 0 && nbbo.BestAsk.Price > 0 {
		arrivalMid = (nbbo.BestBid.Price + nbbo.BestAsk.Price) / 2
	} else if nbbo.BestBid.Price > 0 {
		arrivalMid = nbbo.BestBid.Price
	} else if nbbo.BestAsk.Price > 0 {
		arrivalMid = nbbo.BestAsk.Price
	}

	// 1. Pre-Trade Risk Validation & Atomic Exposure Reservation
	if err := sor.risk.ValidateAndReserve(parent.Side, parent.LimitPrice, parent.Qty, nbbo); err != nil {
		return nil, parent.Qty, err
	}

	// 2. Sweep Consolidated L2 Liquidity across active venues (sorted best price-size first)
	levels := sor.book.SweepLiquidity(parent.Side, parent.LimitPrice)
	if len(levels) == 0 {
		sor.risk.ReleaseReservation(parent.Side, parent.Qty)
		return nil, parent.Qty, ErrNoLiquidity
	}

	// 3. Slice Parent Order across venues, subtracting liquidity already targeted by in-flight IOCs
	remaining := parent.Qty
	var children []ChildOrder
	nowNs := time.Now().UnixNano()

	for _, lvl := range levels {
		if remaining == 0 {
			break
		}
		availQty := sor.availableLevelQty(lvl.VenueID, parent.Side, lvl.Price, lvl.Qty, nowNs)
		if availQty == 0 {
			continue
		}

		sliceQty := remaining
		if availQty < sliceQty {
			sliceQty = availQty
		}

		child := ChildOrder{
			ParentID:    parent.ClientOrderID,
			ChildID:     sor.nextChild.Add(1),
			VenueID:     lvl.VenueID,
			Side:        parent.Side,
			Price:       lvl.Price,
			Qty:         sliceQty,
			TimestampNs: nowNs,
		}

		sor.reserveInflightLiquidity(lvl.VenueID, parent.Side, lvl.Price, sliceQty, nowNs)
		sor.recordChildArrival(child.ChildID, arrivalMid, lvl.Price, nowNs)

		if sor.dispatcher != nil {
			if err := sor.dispatcher.Dispatch(child); err != nil {
				sor.ReleaseInflightLiquidity(lvl.VenueID, parent.Side, lvl.Price, sliceQty)
				sor.removeChildArrival(child.ChildID)
				sor.risk.ReleaseReservation(parent.Side, remaining)
				if len(children) > 0 {
					sor.ParentOrdersRouted.Add(1)
					sor.requestedQty.Add(parent.Qty)
				}
				return children, remaining, err
			}
		}

		children = append(children, child)
		sor.ChildOrdersSent.Add(1)
		remaining -= sliceQty
	}

	// 4. Release reservation for any unfilled IOC remainder
	if remaining > 0 {
		sor.risk.ReleaseReservation(parent.Side, remaining)
	}

	if len(children) > 0 {
		sor.ParentOrdersRouted.Add(1)
		sor.requestedQty.Add(parent.Qty)
		return children, remaining, nil
	}

	return nil, parent.Qty, ErrNoLiquidity
}

// OnExecutionFill updates confirmed inventory and executed volume when a venue confirms a child fill.
func (sor *SmartOrderRouter) OnExecutionFill(side uint8, filledQty uint64) {
	sor.risk.RecordFill(side, filledQty)
	sor.filledQty.Add(filledQty)
}

// OnExecutionFillAt updates confirmed inventory, executed volume, and arrival-mid TCA slippage savings.
func (sor *SmartOrderRouter) OnExecutionFillAt(childID uint64, side uint8, execPrice int64, filledQty uint64) {
	sor.OnExecutionFill(side, filledQty)
	if filledQty == 0 {
		return
	}

	sor.inflightMu.Lock()
	meta, ok := sor.childArrivals[childID]
	sor.inflightMu.Unlock()

	if !ok || meta.arrivalMid <= 0 {
		return
	}
	px := execPrice
	if px <= 0 {
		px = meta.targetPrice
	}
	if px <= 0 {
		return
	}

	var savedBps float64
	if side == protocol.SideBid {
		savedBps = (float64(meta.arrivalMid-px) / float64(meta.arrivalMid)) * 10_000.0
	} else {
		savedBps = (float64(px-meta.arrivalMid) / float64(meta.arrivalMid)) * 10_000.0
	}

	sor.weightedSlipBpsQtySum.Add(int64(math.Round(savedBps*100.0)) * int64(filledQty))
	sor.slipWeightedQty.Add(filledQty)
}

// OnExecutionCancel releases pending risk exposure when an IOC child slice is canceled or rejected.
func (sor *SmartOrderRouter) OnExecutionCancel(side uint8, canceledQty uint64) {
	sor.risk.ReleaseReservation(side, canceledQty)
}

// ReleaseInflightLiquidity frees targeted level depth once an execution report (fill/cancel/reject) arrives.
func (sor *SmartOrderRouter) ReleaseInflightLiquidity(venueID uint8, side uint8, price int64, qty uint64) {
	if qty == 0 {
		return
	}
	key := liquidityKey{venueID: venueID, side: side, price: price}
	sor.inflightMu.Lock()
	if cur, ok := sor.inflightLiquidity[key]; ok {
		if cur.qty <= qty {
			delete(sor.inflightLiquidity, key)
		} else {
			cur.qty -= qty
			sor.inflightLiquidity[key] = cur
		}
	}
	sor.inflightMu.Unlock()
}

func (sor *SmartOrderRouter) recordChildArrival(childID uint64, arrivalMid, targetPrice, nowNs int64) {
	sor.inflightMu.Lock()
	if len(sor.childArrivals) > 4096 {
		for id, entry := range sor.childArrivals {
			if nowNs-entry.createdAtNs > arrivalMidTTLNs {
				delete(sor.childArrivals, id)
			}
		}
	}
	sor.childArrivals[childID] = childArrivalMeta{
		arrivalMid:  arrivalMid,
		targetPrice: targetPrice,
		createdAtNs: nowNs,
	}
	sor.inflightMu.Unlock()
}

func (sor *SmartOrderRouter) removeChildArrival(childID uint64) {
	sor.inflightMu.Lock()
	delete(sor.childArrivals, childID)
	sor.inflightMu.Unlock()
}

func (sor *SmartOrderRouter) availableLevelQty(venueID uint8, side uint8, price int64, displayedQty uint64, nowNs int64) uint64 {
	key := liquidityKey{venueID: venueID, side: side, price: price}
	sor.inflightMu.Lock()
	defer sor.inflightMu.Unlock()

	cur, ok := sor.inflightLiquidity[key]
	if !ok {
		return displayedQty
	}
	if nowNs-cur.updatedAtNs > inflightLiquidityTTLNs {
		delete(sor.inflightLiquidity, key)
		return displayedQty
	}
	if displayedQty <= cur.qty {
		return 0
	}
	return displayedQty - cur.qty
}

func (sor *SmartOrderRouter) reserveInflightLiquidity(venueID uint8, side uint8, price int64, qty uint64, nowNs int64) {
	key := liquidityKey{venueID: venueID, side: side, price: price}
	sor.inflightMu.Lock()
	cur := sor.inflightLiquidity[key]
	cur.qty += qty
	cur.updatedAtNs = nowNs
	sor.inflightLiquidity[key] = cur
	sor.inflightMu.Unlock()
}

// Helper for readable side labels in logs/metrics
func SideString(side uint8) string {
	if side == protocol.SideBid {
		return "BUY"
	}
	return "SELL"
}
