package router

import (
	"errors"
	"sync/atomic"
	"time"

	"github.com/Rachit23110261/aegis-sor.git/internal/orderbook"
	"github.com/Rachit23110261/aegis-sor.git/internal/protocol"
)

var (
	ErrNoLiquidity = errors.New("sor: no executable liquidity at or better than limit price")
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

// SmartOrderRouter validates parent orders through RiskEngine, sweeps ConsolidatedBook,
// slices liquidity across venues, and dispatches child orders.
type SmartOrderRouter struct {
	book       *orderbook.ConsolidatedBook
	risk       *RiskEngine
	dispatcher OrderDispatcher
	nextChild  atomic.Uint64

	ParentOrdersRouted atomic.Uint64
	ChildOrdersSent    atomic.Uint64
}

func NewSmartOrderRouter(book *orderbook.ConsolidatedBook, risk *RiskEngine, dispatcher OrderDispatcher) *SmartOrderRouter {
	return &SmartOrderRouter{
		book:       book,
		risk:       risk,
		dispatcher: dispatcher,
	}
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

	// 3. Slice Parent Order across venues until filled or book depth exhausted
	remaining := parent.Qty
	var children []ChildOrder
	nowNs := time.Now().UnixNano()

	for _, lvl := range levels {
		if remaining == 0 {
			break
		}
		// Determine slice quantity: min(remaining, level qty)
		sliceQty := remaining
		if lvl.Qty < sliceQty {
			sliceQty = lvl.Qty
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

		if sor.dispatcher != nil {
			if err := sor.dispatcher.Dispatch(child); err != nil {
				// Venue gateway failed: release unrouted reservation for this slice and stop
				sor.risk.ReleaseReservation(parent.Side, remaining)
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
	}

	return children, remaining, nil
}

// OnExecutionFill updates confirmed inventory when a venue confirms a child order fill.
func (sor *SmartOrderRouter) OnExecutionFill(side uint8, filledQty uint64) {
	sor.risk.RecordFill(side, filledQty)
}

// Helper for readable side labels in logs/metrics
func SideString(side uint8) string {
	if side == protocol.SideBid {
		return "BUY"
	}
	return "SELL"
}
