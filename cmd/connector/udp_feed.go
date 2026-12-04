package connector

import (
	"errors"
	"fmt"
	"log"
	"net"
	"sync/atomic"
	"time"

	"github.com/Rachit23110261/aegis-sor.git/internal/protocol"
)

const (
	DefaultReadBufferBytes = 4 * 1024 * 1024 // 4 MB OS socket receive buffer
	DefaultStaleThreshold  = 50 * time.Millisecond
)

// FeedStats exposes lock-free atomic telemetry for monitoring and risk checks.
type FeedStats struct {
	PacketsReceived atomic.Uint64
	TicksForwarded  atomic.Uint64
	Heartbeats      atomic.Uint64
	SequenceGaps    atomic.Uint64
	OutOfOrderDrops atomic.Uint64
	MalformedDrops  atomic.Uint64
	LastSeenNs      atomic.Int64
	IsHealthy       atomic.Bool
}

// FeedConfig configures a single venue UDP feed listener.
type FeedConfig struct {
	VenueID        uint8
	VenueName      string
	ListenAddr     string
	ReadBufferSize int
	StaleThreshold time.Duration
}

// UDPFeedWorker ingests binary 36-byte ticks from one exchange over UDP.
type UDPFeedWorker struct {
	cfg         FeedConfig
	conn        *net.UDPConn
	outCh       chan<- protocol.Tick
	expectedSeq uint64
	initialized bool
	Stats       FeedStats
}

func NewUDPFeedWorker(cfg FeedConfig, outCh chan<- protocol.Tick) *UDPFeedWorker {
	if cfg.ReadBufferSize <= 0 {
		cfg.ReadBufferSize = DefaultReadBufferBytes
	}
	if cfg.StaleThreshold <= 0 {
		cfg.StaleThreshold = DefaultStaleThreshold
	}
	return &UDPFeedWorker{
		cfg:   cfg,
		outCh: outCh,
	}
}

// Start binds the UDP socket, tunes the OS receive buffer, and runs the hot ingestion loop
// until stopCh is closed.
func (w *UDPFeedWorker) Start(stopCh <-chan struct{}) error {
	laddr, err := net.ResolveUDPAddr("udp4", w.cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("[Venue %d] resolve UDP addr %s: %w", w.cfg.VenueID, w.cfg.ListenAddr, err)
	}

	conn, err := net.ListenUDP("udp4", laddr)
	if err != nil {
		return fmt.Errorf("[Venue %d] listen UDP %s: %w", w.cfg.VenueID, w.cfg.ListenAddr, err)
	}
	w.conn = conn

	if err := conn.SetReadBuffer(w.cfg.ReadBufferSize); err != nil {
		log.Printf("[Venue %d - %s] warning: failed to set %d-byte read buffer: %v",
			w.cfg.VenueID, w.cfg.VenueName, w.cfg.ReadBufferSize, err)
	}

	// Close the socket when stopCh triggers so ReadFromUDP unblocks immediately.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-stopCh:
			_ = conn.Close()
		case <-done:
		}
	}()

	log.Printf("[Venue %d - %s] listening on UDP %s (recvBuf=%d KB)",
		w.cfg.VenueID, w.cfg.VenueName, w.cfg.ListenAddr, w.cfg.ReadBufferSize/1024)

	// Pre-allocate fixed stack buffer and Tick struct once before entering the hot loop.
	var buf [protocol.TickSize]byte
	var tick protocol.Tick

	for {
		n, _, err := conn.ReadFromUDP(buf[:])
		if err != nil {
			select {
			case <-stopCh:
				return nil
			default:
				if errors.Is(err, net.ErrClosed) {
					return nil
				}
				continue
			}
		}

		w.Stats.PacketsReceived.Add(1)

		if n != protocol.TickSize {
			w.Stats.MalformedDrops.Add(1)
			continue
		}

		if err := protocol.DecodeTick(buf[:n], &tick); err != nil {
			w.Stats.MalformedDrops.Add(1)
			continue
		}

		// Reject packets spoofed or misrouted from a different venue ID.
		if tick.VenueID != w.cfg.VenueID {
			w.Stats.MalformedDrops.Add(1)
			continue
		}

		nowNs := time.Now().UnixNano()
		w.Stats.LastSeenNs.Store(nowNs)

		// Sequence Gap & Out-of-Order Detection (FR-2)
		if !w.initialized {
			w.expectedSeq = tick.SeqNum + 1
			w.initialized = true
			w.Stats.IsHealthy.Store(true)
		} else if tick.SeqNum == w.expectedSeq {
			w.expectedSeq++
		} else if tick.SeqNum > w.expectedSeq {
			missed := tick.SeqNum - w.expectedSeq
			w.Stats.SequenceGaps.Add(missed)
			w.Stats.IsHealthy.Store(false) // Mark venue stale until snapshot/recovery
			log.Printf("[Venue %d - %s] SEQ GAP: expected=%d got=%d (missed %d packets)",
				w.cfg.VenueID, w.cfg.VenueName, w.expectedSeq, tick.SeqNum, missed)
			w.expectedSeq = tick.SeqNum + 1
		} else {
			// tick.SeqNum < w.expectedSeq: duplicate or late out-of-order UDP packet
			w.Stats.OutOfOrderDrops.Add(1)
			continue
		}

		if tick.MsgType == protocol.MsgHeartbeat {
			w.Stats.Heartbeats.Add(1)
			// Restore health if heartbeats arrive cleanly without new gaps
			if w.Stats.SequenceGaps.Load() == 0 {
				w.Stats.IsHealthy.Store(true)
			}
			continue
		}

		// Non-blocking send to downstream order book aggregator so a slow consumer
		// never stalls the OS socket drain loop.
		select {
		case w.outCh <- tick:
			w.Stats.TicksForwarded.Add(1)
		default:
			// Ring/channel full: drop rather than letting OS UDP buffer overflow
		}
	}
}

// IsLive reports whether the venue is healthy and has sent a packet within StaleThreshold.
func (w *UDPFeedWorker) IsLive() bool {
	if !w.Stats.IsHealthy.Load() {
		return false
	}
	last := w.Stats.LastSeenNs.Load()
	if last == 0 {
		return false
	}
	return time.Now().UnixNano()-last <= w.cfg.StaleThreshold.Nanoseconds()
}
