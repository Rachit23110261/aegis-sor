package router

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Rachit23110261/aegis-sor.git/internal/orderbook"
	"github.com/Rachit23110261/aegis-sor.git/internal/protocol"
)

// mockDispatcher captures routed child orders and allows simulating venue failures.
type mockDispatcher struct {
	mu      sync.Mutex
	orders  []ChildOrder
	failAt  int // 1-based call count to return an error (0 = never fail)
	callCnt int
}

func (m *mockDispatcher) Dispatch(order ChildOrder) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.callCnt++
	if m.failAt > 0 && m.callCnt == m.failAt {
		return errors.New("venue gateway disconnected")
	}
	m.orders = append(m.orders, order)
	return nil
}

// setupTestBook creates a 3-venue consolidated book with NBBO:
// BestBid = ₹2950.00 (295000), BestAsk = ₹2950.10 (295010), Mid = ₹2950.05 (295005)
func setupTestBook() *orderbook.ConsolidatedBook {
	cb := orderbook.NewConsolidatedBook(1, 2, 3)

	// Bids
	cb.ApplyTick(protocol.Tick{VenueID: 1, Side: protocol.SideBid, Action: protocol.ActionAdd, Price: 295000, Qty: 200})
	cb.ApplyTick(protocol.Tick{VenueID: 2, Side: protocol.SideBid, Action: protocol.ActionAdd, Price: 294995, Qty: 300})

	// Asks across 3 venues:
	// Venue 2: 100 @ 295010 (Best Ask)
	// Venue 3: 250 @ 295015 (Second best, larger size)
	// Venue 1: 150 @ 295015 (Tied at 295015, smaller size)
	// Venue 1: 400 @ 295030 (Deeper level)
	cb.ApplyTick(protocol.Tick{VenueID: 2, Side: protocol.SideAsk, Action: protocol.ActionAdd, Price: 295010, Qty: 100})
	cb.ApplyTick(protocol.Tick{VenueID: 3, Side: protocol.SideAsk, Action: protocol.ActionAdd, Price: 295015, Qty: 250})
	cb.ApplyTick(protocol.Tick{VenueID: 1, Side: protocol.SideAsk, Action: protocol.ActionAdd, Price: 295015, Qty: 150})
	cb.ApplyTick(protocol.Tick{VenueID: 1, Side: protocol.SideAsk, Action: protocol.ActionAdd, Price: 295030, Qty: 400})

	return cb
}

func TestRiskEngine_KillSwitchAndParams(t *testing.T) {
	cb := setupTestBook()
	risk := NewRiskEngine(RiskConfig{
		MaxOrderQty:           1000,
		MaxOrderNotionalPaise: 50_00_000_00, // ₹50 Lakhs
		MaxNetPosition:        2000,
		PriceCollarBps:        100, // 1%
	})
	sor := NewSmartOrderRouter(cb, risk, &mockDispatcher{})

	// Malformed inputs
	if _, _, err := sor.RouteOrder(ParentOrder{ClientOrderID: 1, Side: protocol.SideBid, LimitPrice: 295010, Qty: 0}); !errors.Is(err, ErrInvalidOrderParams) {
		t.Fatalf("expected ErrInvalidOrderParams for zero qty, got %v", err)
	}
	if _, _, err := sor.RouteOrder(ParentOrder{ClientOrderID: 2, Side: 99, LimitPrice: 295010, Qty: 10}); !errors.Is(err, ErrInvalidOrderParams) {
		t.Fatalf("expected ErrInvalidOrderParams for bad side, got %v", err)
	}

	// Kill switch blocks routing immediately
	risk.TriggerKillSwitch()
	if _, _, err := sor.RouteOrder(ParentOrder{ClientOrderID: 3, Side: protocol.SideBid, LimitPrice: 295010, Qty: 10}); !errors.Is(err, ErrKillSwitchActive) {
		t.Fatalf("expected ErrKillSwitchActive, got %v", err)
	}

	// Resetting kill switch restores normal routing
	risk.ResetKillSwitch()
	children, rem, err := sor.RouteOrder(ParentOrder{ClientOrderID: 4, Side: protocol.SideBid, LimitPrice: 295010, Qty: 50})
	if err != nil || rem != 0 || len(children) != 1 {
		t.Fatalf("expected successful route after reset, got children=%+v rem=%d err=%v", children, rem, err)
	}
}

func TestRiskEngine_FatFingerCollarAndNotionalCap(t *testing.T) {
	cb := setupTestBook() // Mid = 295005 paise (₹2,950.05)
	risk := NewRiskEngine(RiskConfig{
		MaxOrderQty:           500,
		MaxOrderNotionalPaise: 5_00_000_00, // ₹5 Lakhs = 50,000,000 paise (~169 shares max at ₹2,950)
		MaxNetPosition:        1000,
		PriceCollarBps:        50, // 0.50% -> maxDeviation = (295005 * 50) / 10000 = 1475 paise
	})
	sor := NewSmartOrderRouter(cb, risk, &mockDispatcher{})

	// 1. Fat-finger Buy above mid + 1475 (295005 + 1475 = 296480)
	_, _, err := sor.RouteOrder(ParentOrder{
		ClientOrderID: 10,
		Side:          protocol.SideBid,
		LimitPrice:    296500, // 20 paise above collar
		Qty:           10,
	})
	if !errors.Is(err, ErrPriceCollarBreached) {
		t.Fatalf("expected ErrPriceCollarBreached on high buy, got %v", err)
	}

	// 2. Fat-finger Sell below mid - 1475 (295005 - 1475 = 293530)
	_, _, err = sor.RouteOrder(ParentOrder{
		ClientOrderID: 11,
		Side:          protocol.SideAsk,
		LimitPrice:    293500, // 30 paise below collar
		Qty:           10,
	})
	if !errors.Is(err, ErrPriceCollarBreached) {
		t.Fatalf("expected ErrPriceCollarBreached on low sell, got %v", err)
	}

	// 3. Notional cap exceeded (200 shares * 295010 paise = 59,002,000 > 50,000,000)
	_, _, err = sor.RouteOrder(ParentOrder{
		ClientOrderID: 12,
		Side:          protocol.SideBid,
		LimitPrice:    295010,
		Qty:           200,
	})
	if !errors.Is(err, ErrMaxNotionalExceeded) {
		t.Fatalf("expected ErrMaxNotionalExceeded, got %v", err)
	}
}

func TestSmartOrderRouter_MultiVenueOrderSlicing(t *testing.T) {
	cb := setupTestBook()
	risk := NewRiskEngine(RiskConfig{
		MaxOrderQty:           1000,
		MaxOrderNotionalPaise: 50_00_000_00,
		MaxNetPosition:        1000,
		PriceCollarBps:        100,
	})
	disp := &mockDispatcher{}
	sor := NewSmartOrderRouter(cb, risk, disp)

	// Parent Buy order for 420 shares up to limit 295020:
	// Expected slicing across venues by Price-Size priority:
	// Slice 1: Venue 2 -> 100 @ 295010 (remaining: 320)
	// Slice 2: Venue 3 -> 250 @ 295015 (remaining: 70)
	// Slice 3: Venue 1 ->  70 @ 295015 (remaining: 0; Venue 1's 295030 level untouched)
	children, rem, err := sor.RouteOrder(ParentOrder{
		ClientOrderID: 100,
		Side:          protocol.SideBid,
		LimitPrice:    295020,
		Qty:           420,
	})
	if err != nil {
		t.Fatalf("unexpected routing error: %v", err)
	}
	if rem != 0 {
		t.Fatalf("expected 0 remaining qty, got %d", rem)
	}
	if len(children) != 3 {
		t.Fatalf("expected 3 child slices, got %d: %+v", len(children), children)
	}

	want := []struct {
		venue uint8
		price int64
		qty   uint64
	}{
		{venue: 2, price: 295010, qty: 100},
		{venue: 3, price: 295015, qty: 250},
		{venue: 1, price: 295015, qty: 70},
	}

	for i, w := range want {
		if children[i].VenueID != w.venue || children[i].Price != w.price || children[i].Qty != w.qty {
			t.Fatalf("slice[%d] mismatch: got {V:%d P:%d Q:%d}, want {V:%d P:%d Q:%d}",
				i, children[i].VenueID, children[i].Price, children[i].Qty, w.venue, w.price, w.qty)
		}
	}

	// Confirm fills convert pending reservation cleanly into NetPosition
	sor.OnExecutionFill(protocol.SideBid, 420)
	if got := risk.NetPosition(); got != 420 {
		t.Fatalf("expected NetPosition 420 after fills, got %d", got)
	}
	if pending := risk.pendingBuyQty.Load(); pending != 0 {
		t.Fatalf("expected pendingBuyQty 0 after full fill, got %d", pending)
	}
}

func TestRiskEngine_ConcurrentCASPositionLimitStress(t *testing.T) {
	nbbo := orderbook.NBBO{
		BestBid: orderbook.Quote{Price: 295000, Qty: 1000, VenueID: 1},
		BestAsk: orderbook.Quote{Price: 295010, Qty: 1000, VenueID: 1},
	}

	// Firm limit: max 500 shares net long
	risk := NewRiskEngine(RiskConfig{
		MaxOrderQty:    100,
		MaxNetPosition: 500,
		PriceCollarBps: 100,
	})

	// Launch 50 concurrent goroutines each attempting to reserve a 25-share Buy (total demand = 1,250 shares)
	const workers = 50
	const orderQty = 25
	var accepted atomic.Int64
	var rejected atomic.Int64

	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			err := risk.ValidateAndReserve(protocol.SideBid, 295010, orderQty, nbbo)
			if err == nil {
				accepted.Add(1)
			} else if errors.Is(err, ErrPositionLimitBreach) {
				rejected.Add(1)
			} else {
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	wg.Wait()

	// Exactly 20 orders (20 * 25 = 500) must succeed; 30 must be rejected
	if accepted.Load() != 20 || rejected.Load() != 30 {
		t.Fatalf("CAS race failure: accepted=%d (want 20), rejected=%d (want 30)", accepted.Load(), rejected.Load())
	}
	if pending := risk.pendingBuyQty.Load(); pending != 500 {
		t.Fatalf("pendingBuyQty breach: got %d, want exact 500", pending)
	}
}
