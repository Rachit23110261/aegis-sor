package agents

import (
	"math/rand/v2"

	"github.com/Rachit23110261/aegis-sor.git/internal/protocol"
)

// ============================================================================
// 1. Mean Reversion Strategy (Passive Liquidity Provision + Mean-Reverting Sweeps)
// ============================================================================

type MeanReversionParams struct {
	Lookback     int     // Rolling SMA window in ticks (e.g., 15..80)
	DeviationBps float64 // Threshold in basis points from SMA to trigger aggressive fade
	OrderQty     uint64  // Base lot size per order
	PreferredVnu uint8   // Venue affinity (1..NumVenues) for posting passive liquidity
	Seed         uint64  // Per-agent PRNG seed for quote jitter
}

type MeanReversionStrategy struct {
	params        MeanReversionParams
	rng           *rand.Rand
	history       []int64
	sum           int64
	idx           int
	count         int
	lastQuoteTick uint64
	quoteInterval uint64
}

func NewMeanReversionStrategy(p MeanReversionParams) *MeanReversionStrategy {
	if p.Lookback < 2 {
		p.Lookback = 20
	}
	rng := rand.New(rand.NewPCG(p.Seed, p.Seed^0x517CC1B727220A95))
	return &MeanReversionStrategy{
		params:        p,
		rng:           rng,
		history:       make([]int64, p.Lookback),
		quoteInterval: uint64(4 + rng.IntN(8)), // Refresh passive quotes every 4..11 ticks
	}
}

func (s *MeanReversionStrategy) Name() string { return "mean_reversion" }

func (s *MeanReversionStrategy) recordPrice(price int64) int64 {
	if s.count == s.params.Lookback {
		s.sum -= s.history[s.idx]
	} else {
		s.count++
	}
	s.history[s.idx] = price
	s.sum += price
	s.idx = (s.idx + 1) % s.params.Lookback
	return s.sum / int64(s.count)
}

func roundTick(paise int64) int64 {
	if paise < 5 {
		return 5
	}
	return (paise / 5) * 5
}

func (s *MeanReversionStrategy) OnTick(b *Broker, snap MarketSnapshot) []OrderIntent {
	mid := snap.MidPrice
	if snap.BestBid > 0 && snap.BestAsk > 0 {
		mid = (snap.BestBid + snap.BestAsk) / 2
	} else if s.count > 0 {
		// Never use a one-sided BestAsk as MidPrice; anchor to rolling SMA
		mid = s.sum / int64(s.count)
	} else {
		mid = snap.ReferencePrice
	}

	sma := s.recordPrice(mid)
	devOffset := int64((float64(sma) * s.params.DeviationBps) / 10_000.0)
	if devOffset < 10 {
		devOffset = 10
	}

	// 1. Aggressive Mean-Reversion Fade via AegisSOR when price dislocates from SMA
	if s.count >= 10 {
		if mid <= sma-devOffset && snap.BestAsk > 0 {
			return []OrderIntent{{
				BrokerID:   b.ID,
				VenueID:    0, // Multi-venue SOR sweep
				Side:       protocol.SideBid,
				OrderType:  protocol.OrderIOC,
				LimitPrice: snap.BestAsk + 10,
				Qty:        s.params.OrderQty,
			}}
		}
		if mid >= sma+devOffset && snap.BestBid > 0 {
			return []OrderIntent{{
				BrokerID:   b.ID,
				VenueID:    0, // Multi-venue SOR sweep
				Side:       protocol.SideAsk,
				OrderType:  protocol.OrderIOC,
				LimitPrice: roundTick(snap.BestBid - 10),
				Qty:        s.params.OrderQty,
			}}
		}
	}

	// 2. Continuous Passive Two-Sided Liquidity Provision across venues
	if snap.TickNum <= 3 || snap.TickNum-s.lastQuoteTick >= s.quoteInterval {
		s.lastQuoteTick = snap.TickNum
		venue := ((uint8(b.ID) + uint8(snap.TickNum)) % snap.NumVenues) + 1

		// Add slight heterogeneous valuation skew (-8 bps to +8 bps) around SMA
		skewBps := (s.rng.Float64() - 0.5) * 16.0
		halfSpreadBps := 4.0 + s.rng.Float64()*10.0

		fairPx := float64(sma) * (1.0 + skewBps/10_000.0)
		halfSpread := fairPx * (halfSpreadBps / 10_000.0)
		if halfSpread < 5.0 {
			halfSpread = 5.0
		}

		bidPx := roundTick(int64(fairPx - halfSpread))
		askPx := roundTick(int64(fairPx + halfSpread))
		if askPx <= bidPx {
			askPx = bidPx + 5
		}

		return []OrderIntent{
			{
				BrokerID:   b.ID,
				VenueID:    venue,
				Side:       protocol.SideBid,
				OrderType:  protocol.OrderLimit,
				LimitPrice: bidPx,
				Qty:        s.params.OrderQty,
			},
			{
				BrokerID:   b.ID,
				VenueID:    venue,
				Side:       protocol.SideAsk,
				OrderType:  protocol.OrderLimit,
				LimitPrice: askPx,
				Qty:        s.params.OrderQty,
			},
		}
	}

	return nil
}

// ============================================================================
// 2. Momentum Strategy (Trend Breakout Sweeper + Institutional Order Flow)
// ============================================================================

type MomentumParams struct {
	FastWindow   int
	SlowWindow   int
	BreakoutBps  float64
	OrderQty     uint64
	CooldownTick uint64
	Seed         uint64
}

type MomentumStrategy struct {
	params       MomentumParams
	rng          *rand.Rand
	alphaFast    float64
	alphaSlow    float64
	emaFast      float64
	emaSlow      float64
	initialized  bool
	ticksSeen    int
	lastFireTick uint64
}

func NewMomentumStrategy(p MomentumParams) *MomentumStrategy {
	if p.FastWindow < 2 {
		p.FastWindow = 5
	}
	if p.SlowWindow <= p.FastWindow {
		p.SlowWindow = p.FastWindow * 3
	}
	return &MomentumStrategy{
		params:    p,
		rng:       rand.New(rand.NewPCG(p.Seed, p.Seed^0x9E3779B97F4A7C15)),
		alphaFast: 2.0 / float64(p.FastWindow+1),
		alphaSlow: 2.0 / float64(p.SlowWindow+1),
	}
}

func (s *MomentumStrategy) Name() string { return "momentum" }

func (s *MomentumStrategy) OnTick(b *Broker, snap MarketSnapshot) []OrderIntent {
	mid := snap.MidPrice
	if mid <= 0 {
		mid = snap.ReferencePrice
	}
	if mid <= 0 {
		return nil
	}

	px := float64(mid)
	if !s.initialized {
		s.emaFast = px
		s.emaSlow = px
		s.initialized = true
		s.ticksSeen = 1
		return nil
	}

	s.emaFast = s.alphaFast*px + (1.0-s.alphaFast)*s.emaFast
	s.emaSlow = s.alphaSlow*px + (1.0-s.alphaSlow)*s.emaSlow
	s.ticksSeen++

	if snap.TickNum <= 3 || snap.TickNum-s.lastFireTick < s.params.CooldownTick {
		return nil
	}

	divergenceBps := ((s.emaFast - s.emaSlow) / s.emaSlow) * 10_000.0

	// 1. Trend-following breakout sweep via AegisSOR
	if s.ticksSeen >= 8 {
		if divergenceBps >= s.params.BreakoutBps && snap.BestAsk > 0 {
			s.lastFireTick = snap.TickNum
			limitPx := roundTick(snap.BestAsk + (snap.BestAsk*20)/10_000)
			return []OrderIntent{{
				BrokerID:   b.ID,
				VenueID:    0,
				Side:       protocol.SideBid,
				OrderType:  protocol.OrderIOC,
				LimitPrice: limitPx,
				Qty:        s.params.OrderQty,
			}}
		}

		if divergenceBps <= -s.params.BreakoutBps && snap.BestBid > 0 {
			s.lastFireTick = snap.TickNum
			limitPx := roundTick(snap.BestBid - (snap.BestBid*20)/10_000)
			return []OrderIntent{{
				BrokerID:   b.ID,
				VenueID:    0,
				Side:       protocol.SideAsk,
				OrderType:  protocol.OrderIOC,
				LimitPrice: limitPx,
				Qty:        s.params.OrderQty,
			}}
		}
	}

	// 2. Exogenous institutional liquidity demand (~2% chance per tick per broker)
	if s.rng.Float64() < 0.02 {
		s.lastFireTick = snap.TickNum
		if s.rng.IntN(2) == 0 && snap.BestAsk > 0 {
			return []OrderIntent{{
				BrokerID:   b.ID,
				VenueID:    0,
				Side:       protocol.SideBid,
				OrderType:  protocol.OrderIOC,
				LimitPrice: roundTick(snap.BestAsk + (snap.BestAsk*15)/10_000),
				Qty:        s.params.OrderQty,
			}}
		} else if snap.BestBid > 0 {
			return []OrderIntent{{
				BrokerID:   b.ID,
				VenueID:    0,
				Side:       protocol.SideAsk,
				OrderType:  protocol.OrderIOC,
				LimitPrice: roundTick(snap.BestBid - (snap.BestBid*15)/10_000),
				Qty:        s.params.OrderQty,
			}}
		}
	}

	return nil
}
