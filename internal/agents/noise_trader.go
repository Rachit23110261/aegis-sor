package agents

import (
	"math"
	"math/rand/v2"

	"github.com/Rachit23110261/aegis-sor.git/internal/protocol"
)

type NoiseTraderParams struct {
	ArrivalProb float64
	OrderQty    uint64
	SlippageBps float64
	Seed        uint64
}

// NoiseTraderStrategy submits small, uninformed IOC orders via the Smart Order Router
// on a Poisson arrival schedule to generate exogenous flow diversity.
type NoiseTraderStrategy struct {
	params NoiseTraderParams
	rng    *rand.Rand
}

func NewNoiseTraderStrategy(p NoiseTraderParams) *NoiseTraderStrategy {
	if p.ArrivalProb <= 0 || p.ArrivalProb > 1 {
		p.ArrivalProb = 0.15
	}
	if p.OrderQty == 0 {
		p.OrderQty = 1
	}
	if p.SlippageBps <= 0 {
		p.SlippageBps = 25.0
	}
	return &NoiseTraderStrategy{
		params: p,
		rng:    rand.New(rand.NewPCG(p.Seed, p.Seed^0x517CC1B727220A95)),
	}
}

func (n *NoiseTraderStrategy) Name() string { return "Noise Flow" }

func (n *NoiseTraderStrategy) OnTick(b *Broker, snap MarketSnapshot) []OrderIntent {
	if snap.MidPrice <= 0 || n.rng.Float64() > n.params.ArrivalProb {
		return nil
	}

	qty := uint64(1)
	if n.params.OrderQty > 1 {
		qty += uint64(n.rng.IntN(int(n.params.OrderQty)))
	}

	side := protocol.SideBid
	limitPx := int64(math.Round(float64(snap.MidPrice) * (1.0 + n.params.SlippageBps/10_000.0)))
	if n.rng.Float64() < 0.5 {
		side = protocol.SideAsk
		limitPx = int64(math.Round(float64(snap.MidPrice) * (1.0 - n.params.SlippageBps/10_000.0)))
	}
	if limitPx < 1 {
		limitPx = 1
	}

	return []OrderIntent{{
		BrokerID:   b.ID,
		VenueID:    0, // Route through Smart Order Router across all venues
		Side:       side,
		OrderType:  protocol.OrderIOC,
		LimitPrice: limitPx,
		Qty:        qty,
	}}
}
