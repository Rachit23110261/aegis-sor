package gateway

import (
	"fmt"
	"net"
	"sync"
	"sync/atomic"

	"github.com/Rachit23110261/aegis-sor.git/internal/agents"
	"github.com/Rachit23110261/aegis-sor.git/internal/protocol"
	"github.com/Rachit23110261/aegis-sor.git/internal/router"
)

type trackedOrder struct {
	brokerID   uint32
	limitPrice int64
	remQty     uint64
	isSOR      bool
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

	ordersDispatched atomic.Uint64
	reportsReceived  atomic.Uint64
	fillsSettled     atomic.Uint64
	totalVolume      atomic.Uint64
}

func NewUDPGateway(sessionID uint64, venueAddrs map[uint8]string, execListenAddr string, pop *agents.Population) (*UDPGateway, error) {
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
		sessionID:  sessionID,
		venueConns: conns,
		execConn:   execConn,
		pop:        pop,
		inflight:   make(map[uint64]trackedOrder, 65536),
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

// IsOrderOpen reports whether an order is still resting or awaiting terminal execution reports.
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

// sendInternal sends an order message to the appropriate venue and tracks it if it is a new order.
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
		g.mu.Lock()
		g.inflight[msg.OrderID] = trackedOrder{
			brokerID:   msg.BrokerID,
			limitPrice: msg.Price,
			remQty:     msg.Qty,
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

	g.ordersDispatched.Add(1)
	return nil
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

		n, _, err := g.execConn.ReadFromUDP(buf[:])
		if err != nil {
			select {
			case <-stopCh:
				return
			default:
				continue
			}
		}

		for offset := 0; offset+protocol.ExecReportSize <= n; offset += protocol.ExecReportSize {
			if err := protocol.DecodeExecReport(buf[offset:offset+protocol.ExecReportSize], &rep); err != nil {
				continue
			}
			if rep.SessionID != g.sessionID {
				continue
			}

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

			sor := g.sor.Load()
			if rep.Status == protocol.ExecFilled || rep.Status == protocol.ExecPartial {
				g.fillsSettled.Add(1)
				if rep.Side == protocol.SideBid {
					g.totalVolume.Add(rep.LastQty)
				}
				if found && meta.isSOR && sor != nil {
					sor.OnExecutionFill(rep.Side, rep.LastQty)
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
			// Note: once internal/router/sor.go is updated with OnExecutionCancel,
			// release meta.remQty on ExecCanceled / ExecRejected when found && meta.isSOR.

			brokerID := rep.BrokerID
			if found {
				brokerID = meta.brokerID
			}

			if b := g.pop.Get(brokerID); b != nil {
				b.OnExecReport(rep, meta.limitPrice, meta.remQty)
			}
		}
	}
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
