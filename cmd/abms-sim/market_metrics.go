package main

import (
	"encoding/json"
	"math"
	"sync"
)

const volWindowSize = 50

type VenueBookSummary struct {
	VenueID      uint8  `json:"venueId"`
	BestBidPaise int64  `json:"bestBidPaise"`
	BestAskPaise int64  `json:"bestAskPaise"`
	BidDepthQty  uint64 `json:"bidDepthQty"`
	AskDepthQty  uint64 `json:"askDepthQty"`
}

type VenueShareMetric struct {
	VenueID  uint8   `json:"venueId"`
	Label    string  `json:"label"`
	BidQty   uint64  `json:"bidQty"`
	AskQty   uint64  `json:"askQty"`
	TotalQty uint64  `json:"totalQty"`
	SharePct float64 `json:"sharePct"`
	MidPaise int64   `json:"midPaise"`
}

type NBBOMetric struct {
	BestBidPaise int64   `json:"bestBidPaise"`
	BestAskPaise int64   `json:"bestAskPaise"`
	BestBidQty   uint64  `json:"bestBidQty"`
	BestAskQty   uint64  `json:"bestAskQty"`
	BestBidVenue uint8   `json:"bestBidVenue"`
	BestAskVenue uint8   `json:"bestAskVenue"`
	MidPaise     int64   `json:"midPaise"`
	SpreadPaise  int64   `json:"spreadPaise"`
	SpreadBps    float64 `json:"spreadBps"`
	OneSided     bool    `json:"oneSided"`
}

type MicrostructureMetric struct {
	OFI              float64 `json:"ofi"`
	RealizedVolBps   float64 `json:"realizedVolBps"`
	SessionHighPaise int64   `json:"sessionHighPaise"`
	SessionLowPaise  int64   `json:"sessionLowPaise"`
	DriftBps         float64 `json:"driftBps"`
}

type CrossVenueMetric struct {
	InsideBidQty     uint64             `json:"insideBidQty"`
	InsideAskQty     uint64             `json:"insideAskQty"`
	TotalTopDepthQty uint64             `json:"totalTopDepthQty"`
	VenueShares      []VenueShareMetric `json:"venueShares"`
	DispersionBps    float64            `json:"dispersionBps"`
}

type SORExecutionMetric struct {
	ParentOrders     uint64  `json:"parentOrders"`
	ChildSlices      uint64  `json:"childSlices"`
	ExecutedVol      uint64  `json:"executedVol"`
	FillRatePct      float64 `json:"fillRatePct"`
	SlippageSavedBps float64 `json:"slippageSavedBps"`
	RiskRejects      uint64  `json:"riskRejects"`
}

type MarketStatePayload struct {
	NBBO           NBBOMetric           `json:"nbbo"`
	Microstructure MicrostructureMetric `json:"microstructure"`
	CrossVenue     CrossVenueMetric     `json:"crossVenue"`
	SOR            SORExecutionMetric   `json:"sor"`
}

type MarketStateTracker struct {
	mu               sync.Mutex
	p0Paise          int64
	lastMidPaise     int64
	sessionHighPaise int64
	sessionLowPaise  int64

	midHistory []float64
	histIdx    int
	histCount  int
}

func NewMarketStateTracker(p0Paise int64) *MarketStateTracker {
	return &MarketStateTracker{
		p0Paise:          p0Paise,
		lastMidPaise:     p0Paise,
		sessionHighPaise: p0Paise,
		sessionLowPaise:  p0Paise,
		midHistory:       make([]float64, volWindowSize),
	}
}

func (m *MarketStateTracker) Reset(p0Paise int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.p0Paise = p0Paise
	m.lastMidPaise = p0Paise
	m.sessionHighPaise = p0Paise
	m.sessionLowPaise = p0Paise
	m.histIdx = 0
	m.histCount = 0
}

func (m *MarketStateTracker) BuildSnapshot(
	nbbo NBBOMetric,
	venues []VenueBookSummary,
	sor SORExecutionMetric,
) MarketStatePayload {
	m.mu.Lock()
	defer m.mu.Unlock()

	twoSided := nbbo.BestBidPaise > 0 && nbbo.BestAskPaise > 0 && nbbo.BestAskPaise >= nbbo.BestBidPaise
	nbbo.OneSided = !twoSided

	var midFloat float64
	if twoSided {
		nbbo.SpreadPaise = nbbo.BestAskPaise - nbbo.BestBidPaise
		nbbo.MidPaise = (nbbo.BestBidPaise + nbbo.BestAskPaise) / 2
		midFloat = float64(nbbo.BestBidPaise+nbbo.BestAskPaise) / 2.0
		if midFloat > 0 {
			nbbo.SpreadBps = round2((float64(nbbo.SpreadPaise) / midFloat) * 10_000.0)
		}
		m.lastMidPaise = nbbo.MidPaise

		if nbbo.MidPaise > m.sessionHighPaise {
			m.sessionHighPaise = nbbo.MidPaise
		}
		if m.sessionLowPaise == 0 || nbbo.MidPaise < m.sessionLowPaise {
			m.sessionLowPaise = nbbo.MidPaise
		}

		m.midHistory[m.histIdx] = midFloat
		m.histIdx = (m.histIdx + 1) % volWindowSize
		if m.histCount < volWindowSize {
			m.histCount++
		}
	} else if nbbo.BestBidPaise > 0 {
		nbbo.MidPaise = nbbo.BestBidPaise
		midFloat = float64(nbbo.BestBidPaise)
	} else if nbbo.BestAskPaise > 0 {
		nbbo.MidPaise = nbbo.BestAskPaise
		midFloat = float64(nbbo.BestAskPaise)
	} else {
		nbbo.MidPaise = m.lastMidPaise
		midFloat = float64(m.lastMidPaise)
	}

	realizedVolBps := m.computeRollingVolBps()
	driftBps := 0.0
	if m.p0Paise > 0 && midFloat > 0 {
		driftBps = round2(((midFloat - float64(m.p0Paise)) / float64(m.p0Paise)) * 10_000.0)
	}

	var totalBidDepth, totalAskDepth uint64
	var minVenueMid, maxVenueMid float64

	shares := make([]VenueShareMetric, 0, len(venues))
	for _, v := range venues {
		vTotal := v.BidDepthQty + v.AskDepthQty
		totalBidDepth += v.BidDepthQty
		totalAskDepth += v.AskDepthQty

		var vMidPaise int64
		if v.BestBidPaise > 0 && v.BestAskPaise > 0 {
			vMidPaise = (v.BestBidPaise + v.BestAskPaise) / 2
			vm := float64(v.BestBidPaise+v.BestAskPaise) / 2.0
			if minVenueMid == 0 || vm < minVenueMid {
				minVenueMid = vm
			}
			if vm > maxVenueMid {
				maxVenueMid = vm
			}
		}

		shares = append(shares, VenueShareMetric{
			VenueID:  v.VenueID,
			Label:    venueShortLabel(v.VenueID),
			BidQty:   v.BidDepthQty,
			AskQty:   v.AskDepthQty,
			TotalQty: vTotal,
			MidPaise: vMidPaise,
		})
	}

	totalDepth := totalBidDepth + totalAskDepth
	for i := range shares {
		if totalDepth > 0 {
			shares[i].SharePct = round1((float64(shares[i].TotalQty) / float64(totalDepth)) * 100.0)
		}
	}

	ofi := 0.0
	if totalDepth > 0 {
		ofi = round2((float64(totalBidDepth) - float64(totalAskDepth)) / float64(totalDepth))
	}

	dispersionBps := 0.0
	if minVenueMid > 0 && maxVenueMid > minVenueMid && midFloat > 0 {
		dispersionBps = round2(((maxVenueMid - minVenueMid) / midFloat) * 10_000.0)
	}

	sor.FillRatePct = round1(sor.FillRatePct)
	sor.SlippageSavedBps = round2(sor.SlippageSavedBps)

	return MarketStatePayload{
		NBBO: nbbo,
		Microstructure: MicrostructureMetric{
			OFI:              ofi,
			RealizedVolBps:   realizedVolBps,
			SessionHighPaise: m.sessionHighPaise,
			SessionLowPaise:  m.sessionLowPaise,
			DriftBps:         driftBps,
		},
		CrossVenue: CrossVenueMetric{
			InsideBidQty:     nbbo.BestBidQty,
			InsideAskQty:     nbbo.BestAskQty,
			TotalTopDepthQty: totalDepth,
			VenueShares:      shares,
			DispersionBps:    dispersionBps,
		},
		SOR: sor,
	}
}

func (m *MarketStateTracker) computeRollingVolBps() float64 {
	if m.histCount < 3 {
		return 0
	}
	rets := make([]float64, 0, m.histCount-1)
	start := 0
	if m.histCount == volWindowSize {
		start = m.histIdx
	}
	prev := m.midHistory[start]
	for i := 1; i < m.histCount; i++ {
		idx := (start + i) % volWindowSize
		curr := m.midHistory[idx]
		if prev > 0 && curr > 0 {
			rets = append(rets, (curr-prev)/prev)
		}
		prev = curr
	}
	if len(rets) < 2 {
		return 0
	}

	var sum float64
	for _, r := range rets {
		sum += r
	}
	mean := sum / float64(len(rets))

	var sqDiff float64
	for _, r := range rets {
		d := r - mean
		sqDiff += d * d
	}
	std := math.Sqrt(sqDiff / float64(len(rets)-1))
	return round2(std * 10_000.0)
}

func extractVenueSummaries(venuesSnapshot any, maxLevels int) []VenueBookSummary {
	raw, err := json.Marshal(venuesSnapshot)
	if err != nil {
		return nil
	}
	var parsed []struct {
		VenueID uint8 `json:"venueId"`
		Bids    []struct {
			Price int64  `json:"price"`
			Qty   uint64 `json:"qty"`
		} `json:"bids"`
		Asks []struct {
			Price int64  `json:"price"`
			Qty   uint64 `json:"qty"`
		} `json:"asks"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}

	out := make([]VenueBookSummary, 0, len(parsed))
	for _, v := range parsed {
		if v.VenueID == 0 {
			continue
		}
		var bidQty, askQty uint64
		var bestBidPx, bestAskPx int64
		for i, lvl := range v.Bids {
			if maxLevels > 0 && i >= maxLevels {
				break
			}
			if i == 0 {
				bestBidPx = lvl.Price
			}
			bidQty += lvl.Qty
		}
		for i, lvl := range v.Asks {
			if maxLevels > 0 && i >= maxLevels {
				break
			}
			if i == 0 {
				bestAskPx = lvl.Price
			}
			askQty += lvl.Qty
		}
		out = append(out, VenueBookSummary{
			VenueID:      v.VenueID,
			BestBidPaise: bestBidPx,
			BestAskPaise: bestAskPx,
			BidDepthQty:  bidQty,
			AskDepthQty:  askQty,
		})
	}
	return out
}

func venueShortLabel(venueID uint8) string {
	switch venueID {
	case 1:
		return "V1"
	case 2:
		return "V2"
	case 3:
		return "V3"
	default:
		return "V?"
	}
}

func round1(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*10) / 10
}

func round2(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*100) / 100
}
