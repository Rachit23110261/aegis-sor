package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"math"
	"math/rand"
	"net"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Rachit23110261/aegis-sor.git/internal/agents"
	"github.com/Rachit23110261/aegis-sor.git/internal/gateway"
	"github.com/Rachit23110261/aegis-sor.git/internal/orderbook"
	"github.com/Rachit23110261/aegis-sor.git/internal/protocol"
	"github.com/Rachit23110261/aegis-sor.git/internal/router"
	"github.com/Rachit23110261/aegis-sor.git/internal/telemetry"
)

type openPassiveOrder struct {
	orderID  uint64
	venueID  uint8
	brokerID uint32
	placedAt uint64
}

func main() {
	httpAddr := flag.String("http", ":8080", "HTTP/WebSocket telemetry listen address")
	v1Addr := flag.String("v1", "127.0.0.1:9101", "Venue 1 (NSE-SIM) matching engine address")
	v2Addr := flag.String("v2", "127.0.0.1:9102", "Venue 2 (BSE-SIM) matching engine address")
	v3Addr := flag.String("v3", "127.0.0.1:9103", "Venue 3 (MSE-SIM) matching engine address")
	flag.Parse()

	venueAddrs := map[uint8]string{
		1: *v1Addr,
		2: *v2Addr,
		3: *v3Addr,
	}

	stopCh := make(chan struct{})
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	book := orderbook.NewConsolidatedBook(0, 1, 2, 3)
	riskEngine := router.NewRiskEngine(router.RiskConfig{
		MaxOrderQty:           10_000,
		MaxOrderNotionalPaise: 50_00_00_000_00,     // ₹50 Cr per-order cap for high-P0 & HNI cohorts
		MaxGrossExposurePaise: 50_00_00_000_000_00, // ₹5,000 Cr gross exposure cap
		MaxNetPosition:        1_000_000,
		PriceCollarBps:        500,
	})

	hub := telemetry.NewHub(book, riskEngine)
	hub.SetStartHandler(func(ctx context.Context, cfg telemetry.SimConfig) {
		runSimulationSession(ctx, cfg, venueAddrs, book, riskEngine, hub)
	})
	hub.StartServer(*httpAddr, stopCh)

	fmt.Printf("=== AegisSOR Multi-Tenant Execution Gateway Ready ===\n")
	fmt.Printf("Connected Venues: V1=%s | V2=%s | V3=%s\n", *v1Addr, *v2Addr, *v3Addr)
	fmt.Printf("Telemetry & Control UI Server: http://localhost%s\n", *httpAddr)

	<-sigCh
	fmt.Println("\nShutting down gateway...")
	close(stopCh)
}

func runSimulationSession(
	ctx context.Context,
	cfg telemetry.SimConfig,
	venueAddrs map[uint8]string,
	book *orderbook.ConsolidatedBook,
	riskEngine *router.RiskEngine,
	hub *telemetry.Hub,
) {
	hub.SetRunning(true)

	sessionID := uint64(time.Now().UnixNano())
	book.ResetForSession(sessionID)
	p0Paise := int64(math.Round(cfg.P0Rupees * 100.0))

	lastMid := p0Paise
	var tickNum uint64
	var pop *agents.Population
	var gw *gateway.UDPGateway
	var sor *router.SmartOrderRouter

	publishSnapshot := func(t uint64) {
		if pop == nil || gw == nil || sor == nil {
			return
		}
		nbbo := book.GetNBBO()
		orders, reports, fills, vol := gw.Stats()

		statsByCohort := make(map[string]*telemetry.CohortMetrics, len(pop.CohortOrder))
		for _, name := range pop.CohortOrder {
			statsByCohort[name] = &telemetry.CohortMetrics{Name: name}
		}

		for _, b := range pop.Brokers {
			cm, ok := statsByCohort[b.Cohort]
			if !ok {
				cm = &telemetry.CohortMetrics{Name: b.Cohort}
				statsByCohort[b.Cohort] = cm
				pop.CohortOrder = append(pop.CohortOrder, b.Cohort)
			}
			cm.AgentCount++
			cm.TotalPnL += float64(b.PnLPaise(lastMid, p0Paise)) / 100.0
			cm.NetInventory += b.Inventory
			cm.TotalCash += float64(b.CashPaise) / 100.0
		}

		cohortsOut := make([]telemetry.CohortMetrics, 0, len(pop.CohortOrder))
		for _, name := range pop.CohortOrder {
			if cm, ok := statsByCohort[name]; ok {
				cohortsOut = append(cohortsOut, *cm)
			}
		}

		hub.Publish(telemetry.TickTelemetry{
			TimestampMs: time.Now().UnixMilli(),
			Tick:        t,
			TotalTicks:  cfg.TotalTicks,
			ReferenceP0: float64(p0Paise) / 100.0,
			MidPrice:    float64(lastMid) / 100.0,
			BestBid:     float64(nbbo.BestBid.Price) / 100.0,
			BestBidVnu:  nbbo.BestBid.VenueID,
			BestAsk:     float64(nbbo.BestAsk.Price) / 100.0,
			BestAskVnu:  nbbo.BestAsk.VenueID,
			Spread:      float64(nbbo.Spread) / 100.0,
			OrdersSent:  orders,
			ReportsRecv: reports,
			Fills:       fills,
			Volume:      vol,
			SORParents:  sor.ParentOrdersRouted.Load(),
			SORChildren: sor.ChildOrdersSent.Load(),
			RiskChecked: riskEngine.OrdersChecked.Load(),
			RiskRejects: riskEngine.OrdersRejected.Load(),
			Venues:      book.GetDepthSnapshot(8),
			Cohorts:     cohortsOut,
		})
	}

	// Broadcast Running=false immediately when the session finishes or stops so UI controls unlock
	defer func() {
		hub.SetRunning(false)
		publishSnapshot(tickNum)
	}()

	var err error
	pop, err = agents.SpawnSociety(p0Paise, cfg.Cohorts, uint8(len(venueAddrs)), cfg.Seed)
	if err != nil {
		log.Printf("spawn society error: %v", err)
		return
	}

	// Bind ephemeral OS port ("0.0.0.0:0") for ExecReports so concurrent runs never collide
	gw, err = gateway.NewUDPGateway(sessionID, venueAddrs, "0.0.0.0:0", pop)
	if err != nil {
		log.Printf("init udp gateway error: %v", err)
		return
	}
	defer gw.Close()

	sor = router.NewSmartOrderRouter(book, riskEngine, gw)
	gw.AttachSOR(sor)

	sessionStop := make(chan struct{})
	defer close(sessionStop)
	go gw.ListenExecReports(sessionStop)

	// Bind ephemeral OS UDP ports for each venue's Tick stream
	tickPorts := make(map[uint8]uint16, len(venueAddrs))
	for venueID := range venueAddrs {
		addr, err := net.ResolveUDPAddr("udp", "0.0.0.0:0")
		if err != nil {
			log.Printf("resolve ephemeral tick addr: %v", err)
			return
		}
		conn, err := net.ListenUDP("udp", addr)
		if err != nil {
			log.Printf("listen ephemeral tick udp: %v", err)
			return
		}
		_ = conn.SetReadBuffer(4 * 1024 * 1024)
		defer conn.Close()

		tickPorts[venueID] = uint16(conn.LocalAddr().(*net.UDPAddr).Port)

		go func(c *net.UDPConn) {
			var buf [2048]byte
			for {
				select {
				case <-sessionStop:
					return
				default:
				}
				_ = c.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
				n, _, err := c.ReadFromUDP(buf[:])
				if err != nil {
					continue
				}
				for off := 0; off+protocol.TickSize <= n; off += protocol.TickSize {
					var tick protocol.Tick
					if err := protocol.DecodeTick(buf[off:off+protocol.TickSize], &tick); err == nil {
						book.ApplyTick(tick)
					}
				}
			}
		}(conn)
	}

	// Register this SessionID on the 3 persistent C++20 matching servers
	if err := gw.InitRemoteSessions(tickPorts); err != nil {
		log.Printf("init remote sessions error: %v", err)
		return
	}
	defer gw.DestroyRemoteSessions()

	fmt.Printf("[Session %d Started] P0: ₹%.2f | Cohorts: %d | Brokers: %d | Ticks: %d | Pace: %dms | Seed: %d\n",
		sessionID, cfg.P0Rupees, len(pop.CohortOrder), len(pop.Brokers), cfg.TotalTicks, cfg.TickInterval, cfg.Seed)

	// Push tick-0 immediately so the UI transitions to RUNNING and renders all society rows right away
	publishSnapshot(0)

	var nextOrderID atomic.Uint64
	nextOrderID.Store(10_000_000)

	rng := rand.New(rand.NewSource(int64(cfg.Seed)))
	brokerOrder := make([]int, len(pop.Brokers))
	for i := range brokerOrder {
		brokerOrder[i] = i
	}

	var tickCh <-chan time.Time
	if cfg.TickInterval > 0 {
		ticker := time.NewTicker(time.Duration(cfg.TickInterval) * time.Millisecond)
		defer ticker.Stop()
		tickCh = ticker.C
	}

	openQuotes := make([]openPassiveOrder, 0, 4096)

	for {
		if cfg.TotalTicks > 0 && tickNum >= cfg.TotalTicks {
			break
		}

		if tickCh != nil {
			select {
			case <-ctx.Done():
				fmt.Printf("[Session %d Stopped]\n", sessionID)
				return
			case <-tickCh:
			}
		} else {
			select {
			case <-ctx.Done():
				fmt.Printf("[Session %d Stopped]\n", sessionID)
				return
			default:
			}
		}

		if hub.IsPaused() {
			time.Sleep(25 * time.Millisecond)
			continue
		}
		tickNum++

		nbbo := book.GetNBBO()
		mid := lastMid
		// Only update lastMid when both sides are quoted so a temporarily one-sided book never skews mid
		if nbbo.BestBid.Price > 0 && nbbo.BestAsk.Price > 0 {
			mid = (nbbo.BestBid.Price + nbbo.BestAsk.Price) / 2
			lastMid = mid
		}

		nextAddOrderID := nextOrderID.Load()
		snap := agents.MarketSnapshot{
			TickNum:        tickNum,
			ReferencePrice: p0Paise,
			BestBid:        nbbo.BestBid.Price,
			BestAsk:        nbbo.BestAsk.Price,
			MidPrice:       mid,
			NumVenues:      uint8(len(venueAddrs)),
			ActiveOrderID:  &nextAddOrderID,
		}

		keepIdx := 0
		for _, oq := range openQuotes {
			if tickNum-oq.placedAt >= 25 {
				_ = gw.SendDirectOrder(protocol.OrderMsg{
					MsgType:  protocol.MsgCancelOrder,
					VenueID:  oq.venueID,
					BrokerID: oq.brokerID,
					OrderID:  oq.orderID,
				})
			} else {
				openQuotes[keepIdx] = oq
				keepIdx++
			}
		}
		openQuotes = openQuotes[:keepIdx]

		if !riskEngine.IsKillSwitchActive() {
			rng.Shuffle(len(brokerOrder), func(i, j int) {
				brokerOrder[i], brokerOrder[j] = brokerOrder[j], brokerOrder[i]
			})

			for _, idx := range brokerOrder {
				b := pop.Brokers[idx]
				intents := b.Strategy.OnTick(b, snap)
				for _, intent := range intents {
					if intent.VenueID == 0 {
						gw.SetActiveBroker(b.ID)
						_, _, _ = sor.RouteOrder(router.ParentOrder{
							ClientOrderID: nextOrderID.Add(1),
							Side:          intent.Side,
							LimitPrice:    intent.LimitPrice,
							Qty:           intent.Qty,
						})
					} else {
						if !b.CanAffordAndReserve(intent.Side, intent.LimitPrice, intent.Qty) {
							continue
						}
						oid := nextOrderID.Add(1)
						if err := gw.SendDirectOrder(protocol.OrderMsg{
							MsgType:   protocol.MsgNewOrder,
							VenueID:   intent.VenueID,
							Side:      intent.Side,
							OrderType: intent.OrderType,
							BrokerID:  b.ID,
							OrderID:   oid,
							Price:     intent.LimitPrice,
							Qty:       intent.Qty,
						}); err == nil {
							openQuotes = append(openQuotes, openPassiveOrder{
								orderID:  oid,
								venueID:  intent.VenueID,
								brokerID: b.ID,
								placedAt: tickNum,
							})
						}
					}
				}
			}
		}

		if tickNum%10 == 0 || (cfg.TotalTicks > 0 && tickNum == cfg.TotalTicks) {
			publishSnapshot(tickNum)
		}
	}

	fmt.Printf("[Session %d Complete] Finished %d ticks.\n", sessionID, tickNum)
}
