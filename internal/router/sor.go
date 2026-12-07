package router

import (
	"errors"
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

// SmartOrderRouter validates parent orders through RiskEngine, sweeps ConsolidatedBook,
// slices liquidity across venues, and dispatches child orders.
type SmartOrderRouter struct {
	book       *orderbook.ConsolidatedBook
	risk       *RiskEngine
	dispatcher OrderDispatcher
	nextChild  atomic.Uint64

	inflightMu        sync.Mutex
	inflightLiquidity map[liquidityKey]inflightReservation

	ParentOrdersRouted atomic.Uint64
	ChildOrdersSent    atomic.Uint64
}

func NewSmartOrderRouter(book *orderbook.ConsolidatedBook, risk *RiskEngine, dispatcher OrderDispatcher) *SmartOrderRouter {
	sor := &SmartOrderRouter{
		book:              book,
		risk:              risk,
		dispatcher:        dispatcher,
		inflightLiquidity: make(map[liquidityKey]inflightReservation, 256),
	}
	sor.nextChild.Store(childOrderIDOffset)
	return sor
}

// RouteOrder validates a parent order, sweeps the consolidated L2 book across live venues,
// slices the order by price-size priority, and dispatches child orders.
// Returns the slice of dispatched ChildOrders and any unfilled remainder quantity.
func (sor *SmartOrderRouter) RouteOrder(parent ParentOrder) ([]ChildOrder, uint64, error) {
	nbbo := sor.book.GetNBBO()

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

		if sor.dispatcher != nil {
			if err := sor.dispatcher.Dispatch(child); err != nil {
				sor.ReleaseInflightLiquidity(lvl.VenueID, parent.Side, lvl.Price, sliceQty)
				sor.risk.ReleaseReservation(parent.Side, remaining)
				if len(children) > 0 {
					sor.ParentOrdersRouted.Add(1)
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
		return children, remaining, nil
	}

	return nil, parent.Qty, ErrNoLiquidity
}

// OnExecutionFill updates confirmed inventory when a venue confirms a child order fill.
func (sor *SmartOrderRouter) OnExecutionFill(side uint8, filledQty uint64) {
	sor.risk.RecordFill(side, filledQty)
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
