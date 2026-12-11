package main

import (
	"context"
	"fmt"
	"log"
	"math"
	"math/rand"
	"net"
	"sync/atomic"
	"time"

	"github.com/Rachit23110261/aegis-sor.git/internal/agents"
	"github.com/Rachit23110261/aegis-sor.git/internal/gateway"
	"github.com/Rachit23110261/aegis-sor.git/internal/orderbook"
	"github.com/Rachit23110261/aegis-sor.git/internal/protocol"
	"github.com/Rachit23110261/aegis-sor.git/internal/router"
	"github.com/Rachit23110261/aegis-sor.git/internal/telemetry"
)

const quoteMaxAgeTicks uint64 = 25

type openPassiveOrder struct {
	orderID  uint64
	venueID  uint8
	brokerID uint32
	placedAt uint64
}

type simulationSession struct {
	sessionID  uint64
	cfg        telemetry.SimConfig
	venueAddrs map[uint8]string
	book       *orderbook.ConsolidatedBook
	riskEngine *router.RiskEngine
	hub        *telemetry.Hub
	tracker    *MarketStateTracker

	p0Paise     int64
	lastMid     int64
	tickNum     uint64
	nextOrderID atomic.Uint64

	pop         *agents.Population
	gw          *gateway.UDPGateway
	sor         *router.SmartOrderRouter
	rng         *rand.Rand
	brokerOrder []int
	openQuotes  []openPassiveOrder
}

func runSimulationSession(
	ctx context.Context,
	cfg telemetry.SimConfig,
	venueAddrs map[uint8]string,
	book *orderbook.ConsolidatedBook,
	riskEngine *router.RiskEngine,
	hub *telemetry.Hub,
) {
	sessionID := uint64(time.Now().UnixNano())
	p0Paise := int64(math.Round(cfg.P0Rupees * 100.0))

	book.ResetForSession(sessionID)
	riskEngine.Reset()

	s := &simulationSession{
		sessionID:  sessionID,
		cfg:        cfg,
		venueAddrs: venueAddrs,
		book:       book,
		riskEngine: riskEngine,
		hub:        hub,
		tracker:    NewMarketStateTracker(p0Paise),
		p0Paise:    p0Paise,
		lastMid:    p0Paise,
		rng:        rand.New(rand.NewSource(int64(cfg.Seed))),
		openQuotes: make([]openPassiveOrder, 0, 4096),
	}
	s.nextOrderID.Store(10_000_000)

	hub.SetRunning(true)

	cleanup, err := s.setupNetworking()
	if err != nil {
		hub.SetRunning(false)
		log.Printf("[Session %d] setup failed: %v", sessionID, err)
		return
	}
	defer func() {
		cleanup()
		hub.SetRunning(false)
		s.publishSnapshot(s.tickNum)
	}()

	makerBps, takerBps := s.effectiveFees()
	for _, b := range s.pop.Brokers {
		b.SetFeeSchedule(makerBps, takerBps)
	}

	fmt.Printf("[Session %d Started] P0: ₹%.2f | Fees: %.2f/%.2f bps | Cohorts: %d | Brokers: %d | Ticks: %d | Pace: %dms | Seed: %d\n",
		s.sessionID, cfg.P0Rupees, makerBps, takerBps, len(s.pop.CohortOrder), len(s.pop.Brokers), cfg.TotalTicks, cfg.TickInterval, cfg.Seed)

	s.publishSnapshot(0)
	s.runLoop(ctx)
}

func (s *simulationSession) effectiveFees() (float64, float64) {
	makerBps := agents.MakerFeeBps // default 0.5 bps
	if s.cfg.MakerFeeBps != nil {
		makerBps = *s.cfg.MakerFeeBps
	}
	takerBps := agents.TakerFeeBps // default 2.0 bps
	if s.cfg.TakerFeeBps != nil {
		takerBps = *s.cfg.TakerFeeBps
	}
	return makerBps, takerBps
}

func (s *simulationSession) setupNetworking() (func(), error) {
	pop, err := agents.SpawnSociety(
		s.p0Paise,
		s.cfg.Cohorts,
		uint8(len(s.venueAddrs)),
		s.cfg.Seed,
		s.cfg.CompiledCustomAlphas,
	)
	if err != nil {
		return nil, fmt.Errorf("spawn society: %w", err)
	}
	s.pop = pop
	s.brokerOrder = make([]int, len(pop.Brokers))
	for i := range s.brokerOrder {
		s.brokerOrder[i] = i
	}

	gw, err := gateway.NewUDPGateway(s.sessionID, s.venueAddrs, "0.0.0.0:0", pop)
	if err != nil {
		return nil, fmt.Errorf("init udp gateway: %w", err)
	}
	s.gw = gw

	s.sor = router.NewSmartOrderRouter(s.book, s.riskEngine, gw)
	gw.AttachSOR(s.sor)

	sessionStop := make(chan struct{})
	go gw.ListenExecReports(sessionStop)

	tickConns := make([]*net.UDPConn, 0, len(s.venueAddrs))
	closeTickConns := func() {
		for _, c := range tickConns {
			_ = c.Close()
		}
	}

	tickPorts := make(map[uint8]uint16, len(s.venueAddrs))
	for venueID := range s.venueAddrs {
		addr, err := net.ResolveUDPAddr("udp", "0.0.0.0:0")
		if err != nil {
			close(sessionStop)
			closeTickConns()
			gw.Close()
			return nil, fmt.Errorf("resolve ephemeral tick addr: %w", err)
		}
		conn, err := net.ListenUDP("udp", addr)
		if err != nil {
			close(sessionStop)
			closeTickConns()
			gw.Close()
			return nil, fmt.Errorf("listen ephemeral tick udp: %w", err)
		}
		_ = conn.SetReadBuffer(4 * 1024 * 1024)
		tickConns = append(tickConns, conn)
		tickPorts[venueID] = uint16(conn.LocalAddr().(*net.UDPAddr).Port)

		go s.listenVenueTicks(conn, sessionStop)
	}

	if err := gw.InitRemoteSessions(tickPorts); err != nil {
		close(sessionStop)
		closeTickConns()
		gw.Close()
		return nil, fmt.Errorf("init remote sessions: %w", err)
	}

	cleanup := func() {
		gw.DestroyRemoteSessions()
		close(sessionStop)
		closeTickConns()
		gw.Close()
	}
	return cleanup, nil
}

func (s *simulationSession) listenVenueTicks(conn *net.UDPConn, stopCh <-chan struct{}) {
	var buf [2048]byte
	for {
		select {
		case <-stopCh:
			return
		default:
		}
		_ = conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
		n, _, err := conn.ReadFromUDP(buf[:])
		if err != nil {
			continue
		}
		for off := 0; off+protocol.TickSize <= n; off += protocol.TickSize {
			var tick protocol.Tick
			if err := protocol.DecodeTick(buf[off:off+protocol.TickSize], &tick); err == nil {
				s.book.ApplyTick(tick)
			}
		}
	}
}

func (s *simulationSession) runLoop(ctx context.Context) {
	var tickCh <-chan time.Time
	if s.cfg.TickInterval > 0 {
		ticker := time.NewTicker(time.Duration(s.cfg.TickInterval) * time.Millisecond)
		defer ticker.Stop()
		tickCh = ticker.C
	}

	for {
		if s.cfg.TotalTicks > 0 && s.tickNum >= s.cfg.TotalTicks {
			break
		}

		if tickCh != nil {
			select {
			case <-ctx.Done():
				fmt.Printf("[Session %d Stopped]\n", s.sessionID)
				return
			case <-tickCh:
			}
		} else {
			select {
			case <-ctx.Done():
				fmt.Printf("[Session %d Stopped]\n", s.sessionID)
				return
			default:
			}
		}

		if s.hub.IsPaused() {
			time.Sleep(25 * time.Millisecond)
			continue
		}

		s.tickNum++
		nbbo := s.book.GetNBBO()
		if nbbo.BestBid.Price > 0 && nbbo.BestAsk.Price > 0 {
			s.lastMid = (nbbo.BestBid.Price + nbbo.BestAsk.Price) / 2
		}

		for _, b := range s.pop.Brokers {
			b.AccrueTickCarry(s.lastMid)
		}

		s.cancelStaleQuotes()

		if !s.riskEngine.IsKillSwitchActive() {
			s.stepAgents(nbbo)
		}

		if s.tickNum%10 == 0 || (s.cfg.TotalTicks > 0 && s.tickNum == s.cfg.TotalTicks) {
			s.publishSnapshot(s.tickNum)
		}
	}

	fmt.Printf("[Session %d Complete] Finished %d ticks.\n", s.sessionID, s.tickNum)
}

func (s *simulationSession) cancelStaleQuotes() {
	keepIdx := 0
	for _, oq := range s.openQuotes {
		if !s.gw.IsOrderOpen(oq.orderID) {
			continue
		}
		if s.tickNum-oq.placedAt >= quoteMaxAgeTicks {
			if err := s.gw.SendDirectOrder(protocol.OrderMsg{
				MsgType:  protocol.MsgCancelOrder,
				VenueID:  oq.venueID,
				BrokerID: oq.brokerID,
				OrderID:  oq.orderID,
			}); err != nil {
				s.openQuotes[keepIdx] = oq
				keepIdx++
			}
		} else {
			s.openQuotes[keepIdx] = oq
			keepIdx++
		}
	}
	s.openQuotes = s.openQuotes[:keepIdx]
}

func (s *simulationSession) stepAgents(nbbo orderbook.NBBO) {
	s.rng.Shuffle(len(s.brokerOrder), func(i, j int) {
		s.brokerOrder[i], s.brokerOrder[j] = s.brokerOrder[j], s.brokerOrder[i]
	})

	nextAddOrderID := s.nextOrderID.Load()
	snap := agents.MarketSnapshot{
		TickNum:        s.tickNum,
		ReferencePrice: s.p0Paise,
		BestBid:        nbbo.BestBid.Price,
		BestAsk:        nbbo.BestAsk.Price,
		MidPrice:       s.lastMid,
		NumVenues:      uint8(len(s.venueAddrs)),
		ActiveOrderID:  &nextAddOrderID,
	}

	for _, idx := range s.brokerOrder {
		nextAddOrderID = s.nextOrderID.Load()
		b := s.pop.Brokers[idx]
		intents := b.Strategy.OnTick(b, snap)

		for _, intent := range intents {
			if intent.VenueID == 0 {
				s.gw.SetActiveBroker(b.ID)
				_, _, _ = s.sor.RouteOrder(router.ParentOrder{
					ClientOrderID: s.nextOrderID.Add(1),
					Side:          intent.Side,
					LimitPrice:    intent.LimitPrice,
					Qty:           intent.Qty,
				})
				continue
			}

			if !b.CanAffordAndReserve(intent.Side, intent.LimitPrice, intent.Qty) {
				continue
			}
			oid := s.nextOrderID.Add(1)
			if err := s.gw.SendDirectOrder(protocol.OrderMsg{
				MsgType:   protocol.MsgNewOrder,
				VenueID:   intent.VenueID,
				Side:      intent.Side,
				OrderType: intent.OrderType,
				BrokerID:  b.ID,
				OrderID:   oid,
				Price:     intent.LimitPrice,
				Qty:       intent.Qty,
			}); err != nil {
				b.ReleaseReservation(intent.Side, intent.LimitPrice, intent.Qty)
			} else {
				s.openQuotes = append(s.openQuotes, openPassiveOrder{
					orderID:  oid,
					venueID:  intent.VenueID,
					brokerID: b.ID,
					placedAt: s.tickNum,
				})
			}
		}
	}
}

func (s *simulationSession) publishSnapshot(t uint64) {
	if s.pop == nil || s.gw == nil || s.sor == nil {
		return
	}

	nbbo := s.book.GetNBBO()
	venuesSnap := s.book.GetDepthSnapshot(8)
	orders, reports, fills, vol := s.gw.Stats()
	makerBps, takerBps := s.effectiveFees()
	cohorts, totalFeesCollected := s.aggregateCohorts()

	parentOrders, childSlices, execVol, fillRatePct, slippageSavedBps := s.sor.ExecutionStats()
	marketState := s.tracker.BuildSnapshot(
		NBBOMetric{
			BestBidPaise: nbbo.BestBid.Price,
			BestAskPaise: nbbo.BestAsk.Price,
			BestBidQty:   nbbo.BestBid.Qty,
			BestAskQty:   nbbo.BestAsk.Qty,
			BestBidVenue: nbbo.BestBid.VenueID,
			BestAskVenue: nbbo.BestAsk.VenueID,
		},
		extractVenueSummaries(venuesSnap, 5),
		SORExecutionMetric{
			ParentOrders:     parentOrders,
			ChildSlices:      childSlices,
			ExecutedVol:      execVol,
			FillRatePct:      fillRatePct,
			SlippageSavedBps: slippageSavedBps,
			RiskRejects:      s.riskEngine.OrdersRejected.Load(),
		},
	)

	s.hub.Publish(telemetry.TickTelemetry{
		TimestampMs:        time.Now().UnixMilli(),
		Tick:               t,
		TotalTicks:         s.cfg.TotalTicks,
		ReferenceP0:        float64(s.p0Paise) / 100.0,
		MidPrice:           float64(s.lastMid) / 100.0,
		BestBid:            float64(nbbo.BestBid.Price) / 100.0,
		BestBidVnu:         nbbo.BestBid.VenueID,
		BestAsk:            float64(nbbo.BestAsk.Price) / 100.0,
		BestAskVnu:         nbbo.BestAsk.VenueID,
		Spread:             float64(nbbo.Spread) / 100.0,
		OrdersSent:         orders,
		ReportsRecv:        reports,
		Fills:              fills,
		Volume:             vol,
		SORParents:         s.sor.ParentOrdersRouted.Load(),
		SORChildren:        s.sor.ChildOrdersSent.Load(),
		RiskChecked:        s.riskEngine.OrdersChecked.Load(),
		RiskRejects:        s.riskEngine.OrdersRejected.Load(),
		Venues:             venuesSnap,
		Cohorts:            cohorts,
		TotalFeesCollected: totalFeesCollected,
		MakerFeeBps:        makerBps,
		TakerFeeBps:        takerBps,
		MarketState:        marketState,
	})
}

func (s *simulationSession) aggregateCohorts() ([]telemetry.CohortMetrics, float64) {
	statsByCohort := make(map[string]*telemetry.CohortMetrics, len(s.pop.CohortOrder))
	for _, name := range s.pop.CohortOrder {
		statsByCohort[name] = &telemetry.CohortMetrics{Name: name}
	}

	var totalFeesCollected float64
	for _, b := range s.pop.Brokers {
		cm, ok := statsByCohort[b.Cohort]
		if !ok {
			cm = &telemetry.CohortMetrics{Name: b.Cohort}
			statsByCohort[b.Cohort] = cm
			s.pop.CohortOrder = append(s.pop.CohortOrder, b.Cohort)
		}
		snap := b.Snapshot(s.lastMid, s.p0Paise)
		feeRupees := float64(snap.TotalFeesPaise) / 100.0
		cm.AgentCount++
		cm.TotalPnL += float64(snap.PnLPaise) / 100.0
		cm.NetInventory += snap.Inventory
		cm.TotalCash += float64(snap.CashPaise) / 100.0
		cm.TotalFees += feeRupees
		totalFeesCollected += feeRupees
	}

	out := make([]telemetry.CohortMetrics, 0, len(s.pop.CohortOrder))
	for _, name := range s.pop.CohortOrder {
		if cm, ok := statsByCohort[name]; ok {
			out = append(out, *cm)
		}
	}
	return out, totalFeesCollected
}
