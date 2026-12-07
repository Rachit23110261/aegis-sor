package orderbook

import (
	"math"
	"slices"
	"sync"

	"github.com/Rachit23110261/aegis-sor.git/internal/protocol"
)

const MaxVenues = 4 // Index 1..3 for Venues 1, 2, 3

type Quote struct {
	Price   int64
	Qty     uint64
	VenueID uint8
}

type NBBO struct {
	BestBid Quote
	BestAsk Quote
	Spread  int64
}

type VenueL2Book struct {
	VenueID    uint8
	Active     bool
	ManualOff  bool
	Stale      bool
	LastSeq    uint64
	GapCount   uint64
	Bids       map[int64]uint64
	Asks       map[int64]uint64
	BestBid    int64
	BestAsk    int64
	inSnapshot bool
	snapValid  bool
	snapBids   map[int64]uint64
	snapAsks   map[int64]uint64
}

func newVenueL2Book(venueID uint8) *VenueL2Book {
	return &VenueL2Book{
		VenueID:  venueID,
		Active:   true,
		Bids:     make(map[int64]uint64, 256),
		Asks:     make(map[int64]uint64, 256),
		snapBids: make(map[int64]uint64, 32),
		snapAsks: make(map[int64]uint64, 32),
	}
}

type ConsolidatedBook struct {
	mu        sync.RWMutex
	sessionID uint64
	venues    [MaxVenues]*VenueL2Book
	nbbo      NBBO
}

func NewConsolidatedBook(sessionID uint64, venueIDs ...uint8) *ConsolidatedBook {
	cb := &ConsolidatedBook{sessionID: sessionID}
	for _, id := range venueIDs {
		if id > 0 && int(id) < MaxVenues {
			cb.venues[id] = newVenueL2Book(id)
		}
	}
	return cb
}

// Snapshots returns the default 8-level L2 depth snapshot for all venues.
func (cb *ConsolidatedBook) Snapshots() []VenueBookSnapshot {
	return cb.GetDepthSnapshot(8)
}

func (cb *ConsolidatedBook) ResetForSession(sessionID uint64) {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.sessionID = sessionID
	for i := 1; i < MaxVenues; i++ {
		if cb.venues[i] != nil {
			manualOff := cb.venues[i].ManualOff
			cb.venues[i] = newVenueL2Book(uint8(i))
			cb.venues[i].ManualOff = manualOff
			cb.venues[i].Active = !manualOff
		}
	}
	cb.nbbo = NBBO{}
}

func (cb *ConsolidatedBook) SetVenueActive(venueID uint8, active bool) {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	if int(venueID) < MaxVenues && cb.venues[venueID] != nil {
		vb := cb.venues[venueID]
		vb.ManualOff = !active
		vb.Active = active && !vb.Stale
		cb.recomputeNBBO()
	}
}

func (cb *ConsolidatedBook) ApplyTick(t protocol.Tick) {
	if t.VenueID == 0 || int(t.VenueID) >= MaxVenues {
		return
	}

	cb.mu.Lock()
	defer cb.mu.Unlock()

	if t.SessionID != cb.sessionID {
		return
	}

	vb := cb.venues[t.VenueID]
	if vb == nil {
		return
	}

	seqGap := false
	if t.SeqNum > 0 {
		if vb.LastSeq > 0 && t.SeqNum <= vb.LastSeq {
			return
		}
		if vb.LastSeq > 0 && t.SeqNum > vb.LastSeq+1 {
			seqGap = true
			vb.Stale = true
			vb.Active = false
			vb.inSnapshot = false
			vb.snapValid = false
			vb.GapCount++
			cb.recomputeNBBO()
		}
		vb.LastSeq = t.SeqNum
	}

	if t.MsgType == protocol.MsgHeartbeat {
		return
	}

	if t.MsgType == protocol.MsgSnapshot {
		if t.Action == protocol.ActionAdd {
			if seqGap {
				// First packet(s) of this snapshot were dropped; poison until ActionCancel
				vb.inSnapshot = true
				vb.snapValid = false
				return
			}
			if !vb.inSnapshot {
				vb.inSnapshot = true
				vb.snapValid = true
				clear(vb.snapBids)
				clear(vb.snapAsks)
			}
			if vb.snapValid && t.Price > 0 && t.Qty > 0 {
				if t.Side == protocol.SideBid {
					vb.snapBids[t.Price] = t.Qty
				} else if t.Side == protocol.SideAsk {
					vb.snapAsks[t.Price] = t.Qty
				}
			}
			return
		}

		if t.Action == protocol.ActionCancel && t.Price == 0 {
			// Commit if multi-packet snapshot was contiguous, OR if book is genuinely empty with no gap
			if !seqGap && ((vb.inSnapshot && vb.snapValid) || !vb.inSnapshot) {
				clear(vb.Bids)
				clear(vb.Asks)
				if vb.inSnapshot {
					for p, q := range vb.snapBids {
						vb.Bids[p] = q
					}
					for p, q := range vb.snapAsks {
						vb.Asks[p] = q
					}
				}
				vb.recomputeBestBid()
				vb.recomputeBestAsk()
				vb.Stale = false
				vb.Active = !vb.ManualOff
				cb.recomputeNBBO()
			}
			vb.inSnapshot = false
			vb.snapValid = false
		}
		return
	}

	if vb.Stale || t.Price <= 0 {
		return
	}
	if t.Side != protocol.SideBid && t.Side != protocol.SideAsk {
		return
	}

	var levels map[int64]uint64
	if t.Side == protocol.SideBid {
		levels = vb.Bids
	} else {
		levels = vb.Asks
	}

	switch t.Action {
	case protocol.ActionAdd, protocol.ActionUpdate:
		if t.Qty == 0 {
			delete(levels, t.Price)
			if t.Side == protocol.SideBid && t.Price == vb.BestBid {
				vb.recomputeBestBid()
			} else if t.Side == protocol.SideAsk && t.Price == vb.BestAsk {
				vb.recomputeBestAsk()
			}
		} else {
			levels[t.Price] = t.Qty
			if t.Side == protocol.SideBid && t.Price > vb.BestBid {
				vb.BestBid = t.Price
			} else if t.Side == protocol.SideAsk && (vb.BestAsk == 0 || t.Price < vb.BestAsk) {
				vb.BestAsk = t.Price
			}
		}
	case protocol.ActionCancel:
		delete(levels, t.Price)
		if t.Side == protocol.SideBid && t.Price == vb.BestBid {
			vb.recomputeBestBid()
		} else if t.Side == protocol.SideAsk && t.Price == vb.BestAsk {
			vb.recomputeBestAsk()
		}
	default:
		return
	}

	cb.recomputeNBBO()
}

func (vb *VenueL2Book) recomputeBestBid() {
	var maxBid int64
	for price, qty := range vb.Bids {
		if qty > 0 && price > maxBid {
			maxBid = price
		}
	}
	vb.BestBid = maxBid
}

func (vb *VenueL2Book) recomputeBestAsk() {
	var minAsk int64 = math.MaxInt64
	for price, qty := range vb.Asks {
		if qty > 0 && price < minAsk {
			minAsk = price
		}
	}
	if minAsk == math.MaxInt64 {
		vb.BestAsk = 0
	} else {
		vb.BestAsk = minAsk
	}
}

func (cb *ConsolidatedBook) recomputeNBBO() {
	var bestBid Quote
	var bestAsk Quote
	bestAsk.Price = math.MaxInt64

	for i := 1; i < MaxVenues; i++ {
		vb := cb.venues[i]
		if vb == nil || !vb.Active {
			continue
		}

		if vb.BestBid > 0 {
			bidQty := vb.Bids[vb.BestBid]
			if vb.BestBid > bestBid.Price || (vb.BestBid == bestBid.Price && bidQty > bestBid.Qty) {
				bestBid = Quote{VenueID: vb.VenueID, Price: vb.BestBid, Qty: bidQty}
			}
		}

		if vb.BestAsk > 0 {
			askQty := vb.Asks[vb.BestAsk]
			if vb.BestAsk < bestAsk.Price || (vb.BestAsk == bestAsk.Price && askQty > bestAsk.Qty) {
				bestAsk = Quote{VenueID: vb.VenueID, Price: vb.BestAsk, Qty: askQty}
			}
		}
	}

	if bestAsk.Price == math.MaxInt64 {
		bestAsk.Price = 0
	}

	var spread int64
	if bestBid.Price > 0 && bestAsk.Price > 0 {
		spread = bestAsk.Price - bestBid.Price
	}

	cb.nbbo = NBBO{BestBid: bestBid, BestAsk: bestAsk, Spread: spread}
}

func (cb *ConsolidatedBook) GetNBBO() NBBO {
	cb.mu.RLock()
	defer cb.mu.RUnlock()
	return cb.nbbo
}

func (cb *ConsolidatedBook) SweepLiquidity(side uint8, limitPrice int64) []Quote {
	cb.mu.RLock()
	defer cb.mu.RUnlock()

	var quotes []Quote
	for i := 1; i < MaxVenues; i++ {
		vb := cb.venues[i]
		if vb == nil || !vb.Active {
			continue
		}

		if side == protocol.SideBid {
			for price, qty := range vb.Asks {
				if qty > 0 && price <= limitPrice {
					quotes = append(quotes, Quote{VenueID: vb.VenueID, Price: price, Qty: qty})
				}
			}
		} else if side == protocol.SideAsk {
			for price, qty := range vb.Bids {
				if qty > 0 && price >= limitPrice {
					quotes = append(quotes, Quote{VenueID: vb.VenueID, Price: price, Qty: qty})
				}
			}
		}
	}

	slices.SortFunc(quotes, func(a, b Quote) int {
		if a.Price != b.Price {
			if side == protocol.SideBid {
				if a.Price < b.Price {
					return -1
				}
				return 1
			}
			if a.Price > b.Price {
				return -1
			}
			return 1
		}
		if a.Qty != b.Qty {
			if a.Qty > b.Qty {
				return -1
			}
			return 1
		}
		if a.VenueID < b.VenueID {
			return -1
		}
		if a.VenueID > b.VenueID {
			return 1
		}
		return 0
	})

	return quotes
}

type DepthLevel struct {
	Price int64  `json:"price"`
	Qty   uint64 `json:"qty"`
}

type VenueBookSnapshot struct {
	VenueID  uint8        `json:"venueId"`
	Active   bool         `json:"active"`
	Stale    bool         `json:"stale"`
	GapCount uint64       `json:"gapCount"`
	BestBid  int64        `json:"bestBid"`
	BestAsk  int64        `json:"bestAsk"`
	Bids     []DepthLevel `json:"bids"`
	Asks     []DepthLevel `json:"asks"`
}

func (cb *ConsolidatedBook) GetDepthSnapshot(maxLevels int) []VenueBookSnapshot {
	cb.mu.RLock()
	defer cb.mu.RUnlock()

	if maxLevels <= 0 {
		maxLevels = 8
	}

	out := make([]VenueBookSnapshot, 0, MaxVenues-1)
	for i := 1; i < MaxVenues; i++ {
		vb := cb.venues[i]
		if vb == nil {
			continue
		}

		bids := make([]DepthLevel, 0, len(vb.Bids))
		for p, q := range vb.Bids {
			if q > 0 {
				bids = append(bids, DepthLevel{Price: p, Qty: q})
			}
		}
		slices.SortFunc(bids, func(a, b DepthLevel) int {
			if a.Price > b.Price {
				return -1
			}
			if a.Price < b.Price {
				return 1
			}
			return 0
		})
		if len(bids) > maxLevels {
			bids = bids[:maxLevels]
		}

		asks := make([]DepthLevel, 0, len(vb.Asks))
		for p, q := range vb.Asks {
			if q > 0 {
				asks = append(asks, DepthLevel{Price: p, Qty: q})
			}
		}
		slices.SortFunc(asks, func(a, b DepthLevel) int {
			if a.Price < b.Price {
				return -1
			}
			if a.Price > b.Price {
				return 1
			}
			return 0
		})
		if len(asks) > maxLevels {
			asks = asks[:maxLevels]
		}

		out = append(out, VenueBookSnapshot{
			VenueID:  vb.VenueID,
			Active:   vb.Active,
			Stale:    vb.Stale,
			GapCount: vb.GapCount,
			BestBid:  vb.BestBid,
			BestAsk:  vb.BestAsk,
			Bids:     bids,
			Asks:     asks,
		})
	}
	return out
}
