package protocol

import (
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	OrderMsgSize   = 40
	TickSize       = 44
	ExecReportSize = 40

	// OrderMsg.MsgType
	MsgNewOrder       uint8 = 0
	MsgCancelOrder    uint8 = 1
	MsgInitSession    uint8 = 2
	MsgDestroySession uint8 = 3
	MsgTickBarrier    uint8 = 5

	// OrderMsg.Side & Tick.Side (0 = Bid/Buy, 1 = Ask/Sell)
	SideBid  uint8 = 0
	SideAsk  uint8 = 1
	SideBuy  uint8 = SideBid
	SideSell uint8 = SideAsk

	// OrderMsg.OrderType (0 = Resting Limit, 1 = Immediate-Or-Cancel / Marketable Sweep)
	OrderLimit  uint8 = 0
	OrderIOC    uint8 = 1
	OrderMarket uint8 = OrderIOC

	// Tick.MsgType
	MsgIncremental uint8 = 0
	MsgSnapshot    uint8 = 1
	MsgHeartbeat   uint8 = 2

	// Tick.Action
	ActionAdd    uint8 = 0
	ActionUpdate uint8 = 1
	ActionCancel uint8 = 2

	// ExecReport.Status
	ExecNew      uint8 = 0
	ExecPartial  uint8 = 1
	ExecFilled   uint8 = 2
	ExecCanceled uint8 = 3
	ExecRejected uint8 = 4
	ExecTickAck  uint8 = 5
)

var (
	ErrShortBuffer      = errors.New("protocol: buffer too short for binary wire message")
	ErrInvalidWireField = errors.New("protocol: invalid enum field in binary wire message")
)

func SideString(side uint8) string {
	switch side {
	case SideBid:
		return "BUY"
	case SideAsk:
		return "SELL"
	default:
		return fmt.Sprintf("UNKNOWN(%d)", side)
	}
}

func OrderTypeString(orderType uint8) string {
	switch orderType {
	case OrderLimit:
		return "LIMIT"
	case OrderIOC:
		return "IOC/MARKET"
	default:
		return fmt.Sprintf("UNKNOWN(%d)", orderType)
	}
}

func ExecStatusString(status uint8) string {
	switch status {
	case ExecNew:
		return "NEW"
	case ExecPartial:
		return "PARTIAL"
	case ExecFilled:
		return "FILLED"
	case ExecCanceled:
		return "CANCELED"
	case ExecRejected:
		return "REJECTED"
	default:
		return fmt.Sprintf("UNKNOWN(%d)", status)
	}
}

// OrderMsg is the 40-byte wire struct sent from Go SOR/Gateway to a C++ Matching Engine.
type OrderMsg struct {
	SessionID uint64
	MsgType   uint8
	VenueID   uint8
	Side      uint8
	OrderType uint8
	BrokerID  uint32
	OrderID   uint64
	Price     int64  // In paise (or tickPort on MsgInitSession)
	Qty       uint64 // Shares (or execPort on MsgInitSession)
}

func (m OrderMsg) Encode(buf []byte) error {
	if len(buf) < OrderMsgSize {
		return ErrShortBuffer
	}
	binary.LittleEndian.PutUint64(buf[0:8], m.SessionID)
	buf[8] = m.MsgType
	buf[9] = m.VenueID
	buf[10] = m.Side
	buf[11] = m.OrderType
	binary.LittleEndian.PutUint32(buf[12:16], m.BrokerID)
	binary.LittleEndian.PutUint64(buf[16:24], m.OrderID)
	binary.LittleEndian.PutUint64(buf[24:32], uint64(m.Price))
	binary.LittleEndian.PutUint64(buf[32:40], m.Qty)
	return nil
}

func DecodeOrderMsg(buf []byte, out *OrderMsg) error {
	if len(buf) < OrderMsgSize {
		return ErrShortBuffer
	}
	msgType := buf[8]
	side := buf[10]
	orderType := buf[11]
	if msgType > MsgDestroySession {
		return fmt.Errorf("%w: OrderMsg.MsgType=%d", ErrInvalidWireField, msgType)
	}
	if side > SideAsk {
		return fmt.Errorf("%w: OrderMsg.Side=%d", ErrInvalidWireField, side)
	}
	if orderType > OrderIOC {
		return fmt.Errorf("%w: OrderMsg.OrderType=%d", ErrInvalidWireField, orderType)
	}

	out.SessionID = binary.LittleEndian.Uint64(buf[0:8])
	out.MsgType = msgType
	out.VenueID = buf[9]
	out.Side = side
	out.OrderType = orderType
	out.BrokerID = binary.LittleEndian.Uint32(buf[12:16])
	out.OrderID = binary.LittleEndian.Uint64(buf[16:24])
	out.Price = int64(binary.LittleEndian.Uint64(buf[24:32]))
	out.Qty = binary.LittleEndian.Uint64(buf[32:40])
	return nil
}

// Tick is the 44-byte market data delta/snapshot/heartbeat broadcast by a C++ Matching Engine.
// Wire layout requires 1-byte packing on the C++ side so sizeof(Tick) == 44.
type Tick struct {
	SessionID   uint64
	VenueID     uint8
	Side        uint8
	MsgType     uint8
	Action      uint8
	_           [4]byte
	SeqNum      uint64
	Price       int64
	Qty         uint64
	TimestampNs uint32 // Truncated monotonic nanosecond timestamp (wraps every ~4.29s)
}

func (t Tick) Encode(buf []byte) error {
	if len(buf) < TickSize {
		return ErrShortBuffer
	}
	binary.LittleEndian.PutUint64(buf[0:8], t.SessionID)
	buf[8] = t.VenueID
	buf[9] = t.Side
	buf[10] = t.MsgType
	buf[11] = t.Action
	buf[12], buf[13], buf[14], buf[15] = 0, 0, 0, 0
	binary.LittleEndian.PutUint64(buf[16:24], t.SeqNum)
	binary.LittleEndian.PutUint64(buf[24:32], uint64(t.Price))
	binary.LittleEndian.PutUint64(buf[32:40], t.Qty)
	binary.LittleEndian.PutUint32(buf[40:44], t.TimestampNs)
	return nil
}

// EncodeTick preserves backwards compatibility with callers invoking EncodeTick.
func (t Tick) EncodeTick(buf []byte) error {
	return t.Encode(buf)
}

func DecodeTick(buf []byte, out *Tick) error {
	if len(buf) < TickSize {
		return ErrShortBuffer
	}
	side := buf[9]
	msgType := buf[10]
	action := buf[11]
	if side > SideAsk {
		return fmt.Errorf("%w: Tick.Side=%d", ErrInvalidWireField, side)
	}
	if msgType > MsgHeartbeat {
		return fmt.Errorf("%w: Tick.MsgType=%d", ErrInvalidWireField, msgType)
	}
	if action > ActionCancel {
		return fmt.Errorf("%w: Tick.Action=%d", ErrInvalidWireField, action)
	}

	out.SessionID = binary.LittleEndian.Uint64(buf[0:8])
	out.VenueID = buf[8]
	out.Side = side
	out.MsgType = msgType
	out.Action = action
	out.SeqNum = binary.LittleEndian.Uint64(buf[16:24])
	out.Price = int64(binary.LittleEndian.Uint64(buf[24:32]))
	out.Qty = binary.LittleEndian.Uint64(buf[32:40])
	out.TimestampNs = binary.LittleEndian.Uint32(buf[40:44])
	return nil
}

// ExecReport is the 40-byte fill/cancel/reject notification sent from C++ to Go Gateway.
type ExecReport struct {
	SessionID uint64
	VenueID   uint8
	Status    uint8
	Side      uint8
	_         uint8
	BrokerID  uint32
	OrderID   uint64
	LastPrice int64
	LastQty   uint64
	SeqNum    uint64
}

func (e ExecReport) Encode(buf []byte) error {
	if len(buf) < ExecReportSize {
		return ErrShortBuffer
	}
	binary.LittleEndian.PutUint64(buf[0:8], e.SessionID)
	buf[8] = e.VenueID
	buf[9] = e.Status
	buf[10] = e.Side
	buf[11] = 0
	binary.LittleEndian.PutUint32(buf[12:16], e.BrokerID)
	binary.LittleEndian.PutUint64(buf[16:24], e.OrderID)
	binary.LittleEndian.PutUint64(buf[24:32], uint64(e.LastPrice))
	binary.LittleEndian.PutUint64(buf[32:40], e.LastQty)
	return nil
}

func DecodeExecReport(buf []byte, out *ExecReport) error {
	if len(buf) < ExecReportSize {
		return ErrShortBuffer
	}
	status := buf[9]
	side := buf[10]
	if status > ExecRejected {
		return fmt.Errorf("%w: ExecReport.Status=%d", ErrInvalidWireField, status)
	}
	if side > SideAsk {
		return fmt.Errorf("%w: ExecReport.Side=%d", ErrInvalidWireField, side)
	}

	out.SessionID = binary.LittleEndian.Uint64(buf[0:8])
	out.VenueID = buf[8]
	out.Status = status
	out.Side = side
	out.BrokerID = binary.LittleEndian.Uint32(buf[12:16])
	out.OrderID = binary.LittleEndian.Uint64(buf[16:24])
	out.LastPrice = int64(binary.LittleEndian.Uint64(buf[24:32]))
	out.LastQty = binary.LittleEndian.Uint64(buf[32:40])
	return nil
}
