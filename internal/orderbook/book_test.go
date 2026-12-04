package orderbook

import (
	"testing"

	"github.com/Rachit23110261/aegis-sor.git/internal/protocol"
)

func TestConsolidatedBook_NBBOPriceSizePriority(t *testing.T) {
	cb := NewConsolidatedBook(1, 2, 3)

	// Populate Bids across 3 venues:
	// Venue 1: 100 @ ₹2950.00 (295000)
	// Venue 2: 250 @ ₹2950.05 (295005) -> Best Bid (highest price)
	// Venue 3: 150 @ ₹2950.05 (295005) -> Same price as V2, smaller size
	cb.ApplyTick(protocol.Tick{VenueID: 1, Side: protocol.SideBid, Action: protocol.ActionAdd, Price: 295000, Qty: 100})
	cb.ApplyTick(protocol.Tick{VenueID: 2, Side: protocol.SideBid, Action: protocol.ActionAdd, Price: 295005, Qty: 250})
	cb.ApplyTick(protocol.Tick{VenueID: 3, Side: protocol.SideBid, Action: protocol.ActionAdd, Price: 295005, Qty: 150})

	// Populate Asks across 3 venues:
	// Venue 1: 100 @ ₹2950.10 (295010)
	// Venue 2: 300 @ ₹2950.10 (295010) -> Best Ask (tied lowest price, larger size wins)
	// Venue 3: 500 @ ₹2950.15 (295015)
	cb.ApplyTick(protocol.Tick{VenueID: 1, Side: protocol.SideAsk, Action: protocol.ActionAdd, Price: 295010, Qty: 100})
	cb.ApplyTick(protocol.Tick{VenueID: 2, Side: protocol.SideAsk, Action: protocol.ActionAdd, Price: 295010, Qty: 300})
	cb.ApplyTick(protocol.Tick{VenueID: 3, Side: protocol.SideAsk, Action: protocol.ActionAdd, Price: 295015, Qty: 500})

	nbbo := cb.GetNBBO()

	if nbbo.BestBid.VenueID != 2 || nbbo.BestBid.Price != 295005 || nbbo.BestBid.Qty != 250 {
		t.Fatalf("BestBid mismatch: got %+v, want Venue 2 250@295005", nbbo.BestBid)
	}
	if nbbo.BestAsk.VenueID != 2 || nbbo.BestAsk.Price != 295010 || nbbo.BestAsk.Qty != 300 {
		t.Fatalf("BestAsk mismatch: got %+v, want Venue 2 300@295010", nbbo.BestAsk)
	}
	if nbbo.Spread != 5 {
		t.Fatalf("Spread mismatch: got %d paise, want 5 paise", nbbo.Spread)
	}
}

func TestConsolidatedBook_CancelAndUpdatePromotion(t *testing.T) {
	cb := NewConsolidatedBook(1, 2)

	// Venue 1 has two bid levels: 295010 (top) and 295000 (second)
	cb.ApplyTick(protocol.Tick{VenueID: 1, Side: protocol.SideBid, Action: protocol.ActionAdd, Price: 295010, Qty: 100})
	cb.ApplyTick(protocol.Tick{VenueID: 1, Side: protocol.SideBid, Action: protocol.ActionAdd, Price: 295000, Qty: 400})
	// Venue 2 has a bid at 295005
	cb.ApplyTick(protocol.Tick{VenueID: 2, Side: protocol.SideBid, Action: protocol.ActionAdd, Price: 295005, Qty: 200})

	if got := cb.GetNBBO().BestBid; got.VenueID != 1 || got.Price != 295010 {
		t.Fatalf("expected initial BestBid at Venue 1 295010, got %+v", got)
	}

	// Cancel Venue 1's top bid -> Venue 2 (295005) must immediately become NBBO BestBid
	cb.ApplyTick(protocol.Tick{VenueID: 1, Side: protocol.SideBid, Action: protocol.ActionCancel, Price: 295010})

	if got := cb.GetNBBO().BestBid; got.VenueID != 2 || got.Price != 295005 || got.Qty != 200 {
		t.Fatalf("after cancel, expected BestBid Venue 2 200@295005, got %+v", got)
	}

	// Update Venue 2's bid qty to 0 -> must delete level and promote Venue 1's 295000 level
	cb.ApplyTick(protocol.Tick{VenueID: 2, Side: protocol.SideBid, Action: protocol.ActionUpdate, Price: 295005, Qty: 0})

	if got := cb.GetNBBO().BestBid; got.VenueID != 1 || got.Price != 295000 || got.Qty != 400 {
		t.Fatalf("after zero-qty update, expected BestBid Venue 1 400@295000, got %+v", got)
	}
}

func TestConsolidatedBook_StaleVenueExclusion(t *testing.T) {
	cb := NewConsolidatedBook(1, 2)

	// Venue 1 has strictly better prices on both sides
	cb.ApplyTick(protocol.Tick{VenueID: 1, Side: protocol.SideBid, Action: protocol.ActionAdd, Price: 295020, Qty: 100})
	cb.ApplyTick(protocol.Tick{VenueID: 1, Side: protocol.SideAsk, Action: protocol.ActionAdd, Price: 295025, Qty: 100})

	// Venue 2 has wider prices
	cb.ApplyTick(protocol.Tick{VenueID: 2, Side: protocol.SideBid, Action: protocol.ActionAdd, Price: 295000, Qty: 200})
	cb.ApplyTick(protocol.Tick{VenueID: 2, Side: protocol.SideAsk, Action: protocol.ActionAdd, Price: 295040, Qty: 200})

	// Simulate sequence gap / heartbeat timeout on Venue 1
	cb.SetVenueActive(1, false)

	nbbo := cb.GetNBBO()
	if nbbo.BestBid.VenueID != 2 || nbbo.BestBid.Price != 295000 {
		t.Fatalf("expected stale Venue 1 excluded from BestBid, got %+v", nbbo.BestBid)
	}
	if nbbo.BestAsk.VenueID != 2 || nbbo.BestAsk.Price != 295040 {
		t.Fatalf("expected stale Venue 1 excluded from BestAsk, got %+v", nbbo.BestAsk)
	}

	// SweepLiquidity must also ignore inactive Venue 1
	asks := cb.SweepLiquidity(protocol.SideBid, 295050)
	if len(asks) != 1 || asks[0].VenueID != 2 {
		t.Fatalf("expected only Venue 2 in SweepLiquidity while Venue 1 stale, got %+v", asks)
	}

	// Recover Venue 1 -> quotes immediately return
	cb.SetVenueActive(1, true)
	if got := cb.GetNBBO().BestBid.VenueID; got != 1 {
		t.Fatalf("expected recovered Venue 1 to reclaim BestBid, got Venue %d", got)
	}
}

func TestConsolidatedBook_MultiLevelSweepLiquidity(t *testing.T) {
	cb := NewConsolidatedBook(1, 2, 3)

	// Multi-level Asks across venues:
	// V1: 100 @ 295000, 300 @ 295010
	// V2: 150 @ 295005, 200 @ 295010
	// V3: 500 @ 295020 (above limitPrice 295010, should be excluded)
	cb.ApplyTick(protocol.Tick{VenueID: 1, Side: protocol.SideAsk, Action: protocol.ActionAdd, Price: 295000, Qty: 100})
	cb.ApplyTick(protocol.Tick{VenueID: 1, Side: protocol.SideAsk, Action: protocol.ActionAdd, Price: 295010, Qty: 300})
	cb.ApplyTick(protocol.Tick{VenueID: 2, Side: protocol.SideAsk, Action: protocol.ActionAdd, Price: 295005, Qty: 150})
	cb.ApplyTick(protocol.Tick{VenueID: 2, Side: protocol.SideAsk, Action: protocol.ActionAdd, Price: 295010, Qty: 200})
	cb.ApplyTick(protocol.Tick{VenueID: 3, Side: protocol.SideAsk, Action: protocol.ActionAdd, Price: 295020, Qty: 500})

	// Sweep for a Buy order with limitPrice = 295010
	swept := cb.SweepLiquidity(protocol.SideBid, 295010)

	want := []Quote{
		{Price: 295000, Qty: 100, VenueID: 1},
		{Price: 295005, Qty: 150, VenueID: 2},
		{Price: 295010, Qty: 300, VenueID: 1}, // Larger qty wins tie at 295010
		{Price: 295010, Qty: 200, VenueID: 2},
	}

	if len(swept) != len(want) {
		t.Fatalf("swept len mismatch: got %d (%+v), want %d", len(swept), swept, len(want))
	}
	for i := range want {
		if swept[i] != want[i] {
			t.Fatalf("swept[%d] mismatch: got %+v, want %+v", i, swept[i], want[i])
		}
	}
}

func BenchmarkConsolidatedBook_ApplyTick(b *testing.B) {
	cb := NewConsolidatedBook(1, 2, 3)

	// Pre-populate initial price levels so maps don't resize during benchmark
	for v := uint8(1); v <= 3; v++ {
		for p := int64(294950); p <= 295050; p += 5 {
			cb.ApplyTick(protocol.Tick{VenueID: v, Side: protocol.SideBid, Action: protocol.ActionAdd, Price: p, Qty: 100})
			cb.ApplyTick(protocol.Tick{VenueID: v, Side: protocol.SideAsk, Action: protocol.ActionAdd, Price: p + 100, Qty: 100})
		}
	}

	tick := protocol.Tick{
		VenueID: 2,
		Side:    protocol.SideBid,
		Action:  protocol.ActionUpdate,
		Price:   295025,
		Qty:     250,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tick.Qty = uint64(100 + (i & 255))
		cb.ApplyTick(tick)
	}
}
