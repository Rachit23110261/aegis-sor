package gateway

import (
	"context"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Rachit23110261/aegis-sor.git/internal/agents"
	"github.com/Rachit23110261/aegis-sor.git/internal/protocol"
	"github.com/Rachit23110261/aegis-sor.git/internal/router"
)

type trackedOrder struct {
	brokerID   uint32
	limitPrice int64
	remQty     uint64
	orderType  uint8
	isSOR      bool
}

type barrierAckInfo struct {
	tickWatermark uint64
	execWatermark uint64
}

type UDPGateway struct {
	sessionID  uint64
	venueConns map[uint8]*net.UDPConn
	execConn   *net.UDPConn
	pop        *agents.Population
	sor        atomic.Pointer[router.SmartOrderRouter]

	activeBroker atomic.Uint32

	mu       sync.Mutex
	inflight map[uint64]trackedOrder

	// Per-broker execution attribution
	brokerFills   sync.Map // map[uint32]*atomic.Uint64
	brokerVolume  sync.Map // map[uint32]*atomic.Uint64
	orderToBroker sync.Map // map[uint64]uint32

	// Per-venue lock-step barrier & sequence watermark tracking
	venueCumulativeOrders sync.Map // map[uint8]*atomic.Uint64
	venueTicksReceived    sync.Map // map[uint8]*atomic.Uint64
	venueExecsReceived    sync.Map // map[uint8]*atomic.Uint64
	venueLastTickSeq      sync.Map // map[uint8]uint64
	sequenceGaps          atomic.Uint64

	barrierMu      sync.Mutex
	barrierAcks    map[string]chan struct{}
	barrierResults map[string]barrierAckInfo

	ordersDispatched atomic.Uint64
	reportsReceived  atomic.Uint64
	fillsSettled     atomic.Uint64
	totalVolume      atomic.Uint64
}

func NewUDPGateway(
	sessionID uint64,
	venueAddrs map[uint8]string,
	execListenAddr string,
	pop *agents.Population,
) (*UDPGateway, error) {
	udpExecAddr, err := net.ResolveUDPAddr("udp", execListenAddr)
	if err != nil {
		return nil, fmt.Errorf("gateway: resolve exec addr: %w", err)
	}

	execConn, err := net.ListenUDP("udp", udpExecAddr)
	if err != nil {
		return nil, fmt.Errorf("gateway: listen exec udp: %w", err)
	}
	_ = execConn.SetReadBuffer(4 * 1024 * 1024)

	conns := make(map[uint8]*net.UDPConn, len(venueAddrs))
	closeAll := func() {
		_ = execConn.Close()
		for _, c := range conns {
			_ = c.Close()
		}
	}

	for venueID, addrStr := range venueAddrs {
		raddr, err := net.ResolveUDPAddr("udp", addrStr)
		if err != nil {
			closeAll()
			return nil, fmt.Errorf("gateway: resolve venue %d addr %s: %w", venueID, addrStr, err)
		}
		conn, err := net.DialUDP("udp", nil, raddr)
		if err != nil {
			closeAll()
			return nil, fmt.Errorf("gateway: dial venue %d (%s): %w", venueID, addrStr, err)
		}
		_ = conn.SetWriteBuffer(4 * 1024 * 1024)
		conns[venueID] = conn
	}

	return &UDPGateway{
		sessionID:      sessionID,
		venueConns:     conns,
		execConn:       execConn,
		pop:            pop,
		inflight:       make(map[uint64]trackedOrder, 65536),
		barrierAcks:    make(map[string]chan struct{}, 64),
		barrierResults: make(map[string]barrierAckInfo, 64),
	}, nil
}

func (g *UDPGateway) ExecPort() uint16 {
	if addr, ok := g.execConn.LocalAddr().(*net.UDPAddr); ok {
		return uint16(addr.Port)
	}
	return 0
}

func (g *UDPGateway) InitRemoteSessions(tickPorts map[uint8]uint16) error {
	execPort := g.ExecPort()
	for venueID, conn := range g.venueConns {
		tickPort, ok := tickPorts[venueID]
		if !ok {
			return fmt.Errorf("gateway: missing tickPort for venue %d", venueID)
		}
		msg := protocol.OrderMsg{
			SessionID: g.sessionID,
			MsgType:   protocol.MsgInitSession,
			VenueID:   venueID,
			Price:     int64(tickPort),
			Qty:       uint64(execPort),
		}
		var buf [protocol.OrderMsgSize]byte
		if err := msg.Encode(buf[:]); err != nil {
			return err
		}
		if _, err := conn.Write(buf[:]); err != nil {
			return fmt.Errorf("gateway: init session on venue %d: %w", venueID, err)
		}
	}
	return nil
}

func (g *UDPGateway) DestroyRemoteSessions() {
	for venueID, conn := range g.venueConns {
		msg := protocol.OrderMsg{
			SessionID: g.sessionID,
			MsgType:   protocol.MsgDestroySession,
			VenueID:   venueID,
		}
		var buf [protocol.OrderMsgSize]byte
		if err := msg.Encode(buf[:]); err == nil {
			_, _ = conn.Write(buf[:])
		}
	}
}

func (g *UDPGateway) AttachSOR(sor *router.SmartOrderRouter) {
	g.sor.Store(sor)
}

func (g *UDPGateway) SetActiveBroker(brokerID uint32) {
	g.activeBroker.Store(brokerID)
}

func (g *UDPGateway) IsOrderOpen(orderID uint64) bool {
	g.mu.Lock()
	_, open := g.inflight[orderID]
	g.mu.Unlock()
	return open
}

func (g *UDPGateway) Dispatch(child router.ChildOrder) error {
	brokerID := g.activeBroker.Load()
	b := g.pop.Get(brokerID)
	if b == nil {
		return fmt.Errorf("gateway: unknown active broker %d", brokerID)
	}

	if !b.CanAffordAndReserve(child.Side, child.Price, child.Qty) {
		return fmt.Errorf("gateway: broker %d insufficient funds/inventory for slice", brokerID)
	}

	msg := protocol.OrderMsg{
		SessionID: g.sessionID,
		MsgType:   protocol.MsgNewOrder,
		VenueID:   child.VenueID,
		Side:      child.Side,
		OrderType: protocol.OrderIOC,
		BrokerID:  brokerID,
		OrderID:   child.ChildID,
		Price:     child.Price,
		Qty:       child.Qty,
	}

	if err := g.sendInternal(msg, true); err != nil {
		b.ReleaseReservation(child.Side, child.Price, child.Qty)
		return err
	}
	return nil
}

func (g *UDPGateway) SendDirectOrder(msg protocol.OrderMsg) error {
	msg.SessionID = g.sessionID
	return g.sendInternal(msg, false)
}

func (g *UDPGateway) sendInternal(msg protocol.OrderMsg, isSOR bool) error {
	conn, ok := g.venueConns[msg.VenueID]
	if !ok {
		return fmt.Errorf("gateway: unknown venue %d", msg.VenueID)
	}

	var buf [protocol.OrderMsgSize]byte
	if err := msg.Encode(buf[:]); err != nil {
		return err
	}

	if msg.MsgType == protocol.MsgNewOrder {
		if msg.OrderID != 0 && msg.BrokerID != 0 {
			g.orderToBroker.Store(msg.OrderID, msg.BrokerID)
		}
		g.mu.Lock()
		g.inflight[msg.OrderID] = trackedOrder{
			brokerID:   msg.BrokerID,
			limitPrice: msg.Price,
			remQty:     msg.Qty,
			orderType:  msg.OrderType,
			isSOR:      isSOR,
		}
		g.mu.Unlock()
	}

	if _, err := conn.Write(buf[:]); err != nil {
		if msg.MsgType == protocol.MsgNewOrder {
			g.mu.Lock()
			delete(g.inflight, msg.OrderID)
			g.mu.Unlock()
		}
		return err
	}

	if msg.MsgType == protocol.MsgNewOrder || msg.MsgType == protocol.MsgCancelOrder {
		vc, _ := g.venueCumulativeOrders.LoadOrStore(msg.VenueID, &atomic.Uint64{})
		vc.(*atomic.Uint64).Add(1)
	}

	g.ordersDispatched.Add(1)
	return nil
}

// ObserveTick records every decoded Tick packet for sequence-gap detection and barrier sync.
func (g *UDPGateway) ObserveTick(tick protocol.Tick) {
	if tick.SessionID != g.sessionID {
		return
	}
	tc, _ := g.venueTicksReceived.LoadOrStore(tick.VenueID, &atomic.Uint64{})
	tc.(*atomic.Uint64).Add(1)

	if tick.SeqNum > 0 {
		if prev, loaded := g.venueLastTickSeq.LoadOrStore(tick.VenueID, tick.SeqNum); loaded {
			if prevSeq := prev.(uint64); tick.SeqNum > prevSeq+1 {
				g.sequenceGaps.Add(tick.SeqNum - prevSeq - 1)
			}
			if tick.SeqNum > prev.(uint64) {
				g.venueLastTickSeq.Store(tick.VenueID, tick.SeqNum)
			}
		}
	}
}

func (g *UDPGateway) ListenExecReports(stopCh <-chan struct{}) {
	var buf [2048]byte
	var rep protocol.ExecReport

	for {
		select {
		case <-stopCh:
			return
		default:
		}

		_ = g.execConn.SetReadDeadline(time.Now().Add(25 * time.Millisecond))
		n, _, err := g.execConn.ReadFromUDP(buf[:])
		if err != nil {
			continue
		}

		for offset := 0; offset+protocol.ExecReportSize <= n; offset += protocol.ExecReportSize {
			if err := protocol.DecodeExecReport(buf[offset:offset+protocol.ExecReportSize], &rep); err != nil {
				continue
			}
			if rep.SessionID != g.sessionID {
				continue
			}

			if rep.Status == protocol.ExecTickAck {
				key := fmt.Sprintf("%d:%d", rep.VenueID, rep.OrderID)
				g.barrierMu.Lock()
				g.barrierResults[key] = barrierAckInfo{
					tickWatermark: rep.LastQty,
					execWatermark: uint64(rep.LastPrice),
				}
				if ch, ok := g.barrierAcks[key]; ok {
					delete(g.barrierAcks, key)
					close(ch)
				}
				g.barrierMu.Unlock()
				continue
			}

			ec, _ := g.venueExecsReceived.LoadOrStore(rep.VenueID, &atomic.Uint64{})
			ec.(*atomic.Uint64).Add(1)
			g.reportsReceived.Add(1)

			g.mu.Lock()
			meta, found := g.inflight[rep.OrderID]
			if found {
				if rep.Status == protocol.ExecPartial || rep.Status == protocol.ExecFilled {
					if meta.remQty >= rep.LastQty {
						meta.remQty -= rep.LastQty
					} else {
						meta.remQty = 0
					}
					g.inflight[rep.OrderID] = meta
				}
				if rep.Status == protocol.ExecFilled ||
					rep.Status == protocol.ExecCanceled ||
					rep.Status == protocol.ExecRejected {
					delete(g.inflight, rep.OrderID)
				}
			}
			g.mu.Unlock()

			brokerID := rep.BrokerID
			if found {
				brokerID = meta.brokerID
			} else if brokerID == 0 {
				if v, ok := g.orderToBroker.Load(rep.OrderID); ok {
					brokerID = v.(uint32)
				}
			}

			sor := g.sor.Load()
			if rep.Status == protocol.ExecFilled || rep.Status == protocol.ExecPartial {
				g.fillsSettled.Add(1)
				if rep.Side == protocol.SideBid {
					g.totalVolume.Add(rep.LastQty)
				}
				if brokerID != 0 {
					g.recordBrokerFill(brokerID, rep.LastQty)
				}
				if found && meta.isSOR && sor != nil {
					sor.OnExecutionFillAt(rep.OrderID, rep.Side, rep.LastPrice, rep.LastQty)
					sor.ReleaseInflightLiquidity(rep.VenueID, rep.Side, meta.limitPrice, rep.LastQty)
				}
			}

			if rep.Status == protocol.ExecCanceled || rep.Status == protocol.ExecRejected {
				if found && meta.isSOR && sor != nil {
					unfilled := meta.remQty
					if unfilled == 0 {
						unfilled = rep.LastQty
					}
					sor.OnExecutionCancel(rep.Side, unfilled)
					sor.ReleaseInflightLiquidity(rep.VenueID, rep.Side, meta.limitPrice, unfilled)
				}
			}

			if b := g.pop.Get(brokerID); b != nil {
				isMaker := found && !meta.isSOR && meta.orderType == protocol.OrderLimit
				b.OnExecReportWithFee(rep, meta.limitPrice, meta.remQty, isMaker)
			}
		}
	}
}

// SyncTickBarrier enforces lock-step deterministic execution across all venues for tickNum
// and verifies zero packet loss on both Tick and ExecReport UDP streams.
func (g *UDPGateway) SyncTickBarrier(ctx context.Context, tickNum uint64, timeout time.Duration) error {
	waitChans := make(map[uint8]chan struct{}, len(g.venueConns))
	expectedByVenue := make(map[uint8]uint64, len(g.venueConns))

	g.barrierMu.Lock()
	for venueID := range g.venueConns {
		key := fmt.Sprintf("%d:%d", venueID, tickNum)
		ch := make(chan struct{})
		g.barrierAcks[key] = ch
		waitChans[venueID] = ch

		var cum uint64
		if vc, ok := g.venueCumulativeOrders.Load(venueID); ok {
			cum = vc.(*atomic.Uint64).Load()
		}
		expectedByVenue[venueID] = cum
	}
	g.barrierMu.Unlock()

	sendBarriers := func() error {
		for venueID, conn := range g.venueConns {
			msg := protocol.OrderMsg{
				SessionID: g.sessionID,
				MsgType:   protocol.MsgTickBarrier,
				VenueID:   venueID,
				OrderID:   tickNum,
				Qty:       expectedByVenue[venueID],
			}
			var buf [protocol.OrderMsgSize]byte
			if err := msg.Encode(buf[:]); err != nil {
				return err
			}
			if _, err := conn.Write(buf[:]); err != nil {
				return err
			}
		}
		return nil
	}

	if err := sendBarriers(); err != nil {
		return err
	}

	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	retry := time.NewTicker(15 * time.Millisecond)
	defer retry.Stop()

	for venueID, ch := range waitChans {
	WaitVenue:
		for {
			select {
			case <-ch:
				break WaitVenue
			case <-retry.C:
				_ = sendBarriers()
			case <-deadline.C:
				return fmt.Errorf("gateway: tick %d barrier timeout waiting for venue %d", tickNum, venueID)
			case <-ctx.Done():
				return ctx.Err()
			}
		}

		key := fmt.Sprintf("%d:%d", venueID, tickNum)
		g.barrierMu.Lock()
		info := g.barrierResults[key]
		delete(g.barrierResults, key)
		g.barrierMu.Unlock()

		// Allow brief OS wakeup grace for the parallel tickConn UDP socket to drain up to info.tickWatermark
		drainDeadline := time.Now().Add(10 * time.Millisecond)
		for {
			var recvTicks uint64
			if tc, ok := g.venueTicksReceived.Load(venueID); ok {
				recvTicks = tc.(*atomic.Uint64).Load()
			}
			if recvTicks >= info.tickWatermark || time.Now().After(drainDeadline) {
				if recvTicks < info.tickWatermark {
					g.sequenceGaps.Add(info.tickWatermark - recvTicks)
				}
				break
			}
			time.Sleep(50 * time.Microsecond)
		}

		var recvExecs uint64
		if ec, ok := g.venueExecsReceived.Load(venueID); ok {
			recvExecs = ec.(*atomic.Uint64).Load()
		}
		if recvExecs < info.execWatermark {
			g.sequenceGaps.Add(info.execWatermark - recvExecs)
		}
	}

	return nil
}

func (g *UDPGateway) SequenceGaps() uint64 {
	return g.sequenceGaps.Load()
}

func (g *UDPGateway) recordBrokerFill(brokerID uint32, qty uint64) {
	if brokerID == 0 || qty == 0 {
		return
	}
	fc, _ := g.brokerFills.LoadOrStore(brokerID, &atomic.Uint64{})
	fc.(*atomic.Uint64).Add(1)

	vc, _ := g.brokerVolume.LoadOrStore(brokerID, &atomic.Uint64{})
	vc.(*atomic.Uint64).Add(qty)
}

func (g *UDPGateway) BrokerFillStats(brokerID uint32) (fills uint64, volume uint64) {
	if fc, ok := g.brokerFills.Load(brokerID); ok {
		fills = fc.(*atomic.Uint64).Load()
	}
	if vc, ok := g.brokerVolume.Load(brokerID); ok {
		volume = vc.(*atomic.Uint64).Load()
	}
	return fills, volume
}

func (g *UDPGateway) Stats() (orders, reports, fills, volume uint64) {
	return g.ordersDispatched.Load(),
		g.reportsReceived.Load(),
		g.fillsSettled.Load(),
		g.totalVolume.Load()
}

func (g *UDPGateway) Close() {
	_ = g.execConn.Close()
	for _, conn := range g.venueConns {
		_ = conn.Close()
	}
}
