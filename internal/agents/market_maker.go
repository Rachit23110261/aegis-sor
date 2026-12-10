package agents

import (
	"math"
	"math/rand/v2"

	"github.com/Rachit23110261/aegis-sor.git/internal/protocol"
)

type MarketMakerParams struct {
	HalfSpreadBps float64
	InvSkewBps    float64
	OrderQty      uint64
	MaxInventory  int64
	NumVenues     uint8
	Seed          uint64
}

// MarketMakerStrategy provides two-sided passive limit liquidity across venues
// with reservation-price skew proportional to net inventory.
type MarketMakerStrategy struct {
	params MarketMakerParams
	rng    *rand.Rand
}

func NewMarketMakerStrategy(p MarketMakerParams) *MarketMakerStrategy {
	if p.HalfSpreadBps <= 0 {
		p.HalfSpreadBps = 5.0
	}
	if p.OrderQty == 0 {
		p.OrderQty = 10
	}
	if p.MaxInventory <= 0 {
		p.MaxInventory = 500
	}
	if p.NumVenues == 0 {
		p.NumVenues = 3
	}
	return &MarketMakerStrategy{
		params: p,
		rng:    rand.New(rand.NewPCG(p.Seed, p.Seed^0x9E3779B97F4A7C15)),
	}
}

func (m *MarketMakerStrategy) Name() string { return "Market Maker" }

func (m *MarketMakerStrategy) OnTick(b *Broker, snap MarketSnapshot) []OrderIntent {
	fairMid := snap.MidPrice
	if fairMid <= 0 {
		fairMid = snap.ReferencePrice
	}
	if fairMid <= 0 {
		return nil
	}

	// Stagger refreshes slightly so quotes distribute across ticks and venues
	if m.rng.Float64() < 0.35 {
		return nil
	}

	inv := b.GetInventory()
	invRatio := clampFloat(float64(inv)/float64(m.params.MaxInventory), -1.5, 1.5)
	skewBps := invRatio * m.params.InvSkewBps
	venueID := uint8(m.rng.IntN(int(m.params.NumVenues))) + 1

	var intents []OrderIntent

	if inv < m.params.MaxInventory {
		bidOffsetBps := m.params.HalfSpreadBps + skewBps
		if bidOffsetBps < 0.5 {
			bidOffsetBps = 0.5
		}
		bidPx := int64(math.Round(float64(fairMid) * (1.0 - bidOffsetBps/10_000.0)))
		if bidPx >= 1 {
			intents = append(intents, OrderIntent{
				BrokerID:   b.ID,
				VenueID:    venueID,
				Side:       protocol.SideBid,
				OrderType:  protocol.OrderLimit,
				LimitPrice: bidPx,
				Qty:        m.params.OrderQty,
			})
		}
	}

	if inv > -m.params.MaxInventory {
		askOffsetBps := m.params.HalfSpreadBps - skewBps
		if askOffsetBps < 0.5 {
			askOffsetBps = 0.5
		}
		askPx := int64(math.Round(float64(fairMid) * (1.0 + askOffsetBps/10_000.0)))
		if askPx >= 1 {
			intents = append(intents, OrderIntent{
				BrokerID:   b.ID,
				VenueID:    venueID,
				Side:       protocol.SideAsk,
				OrderType:  protocol.OrderLimit,
				LimitPrice: askPx,
				Qty:        m.params.OrderQty,
			})
		}
	}

	return intents
}
