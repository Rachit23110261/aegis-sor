package connector

import (
	"net"
	"testing"
	"time"

	"github.com/Rachit23110261/aegis-sor.git/internal/protocol"
)

// getFreeUDPAddr finds an available ephemeral localhost UDP port so tests never collide.
func getFreeUDPAddr(t *testing.T) string {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("failed to allocate free UDP port: %v", err)
	}
	addr := conn.LocalAddr().String()
	_ = conn.Close()
	return addr
}

func sendTick(t *testing.T, conn *net.UDPConn, tick protocol.Tick) {
	t.Helper()
	var buf [protocol.TickSize]byte
	if err := tick.Encode(buf[:]); err != nil {
		t.Fatalf("encode tick failed: %v", err)
	}
	if _, err := conn.Write(buf[:]); err != nil {
		t.Fatalf("UDP write failed: %v", err)
	}
}

func TestUDPFeedWorker_NormalIngestionAndHeartbeats(t *testing.T) {
	addr := getFreeUDPAddr(t)
	outCh := make(chan protocol.Tick, 16)
	stopCh := make(chan struct{})
	defer close(stopCh)

	worker := NewUDPFeedWorker(FeedConfig{
		VenueID:        1,
		VenueName:      "TEST-EX",
		ListenAddr:     addr,
		StaleThreshold: 100 * time.Millisecond,
	}, outCh)

	errCh := make(chan error, 1)
	// runs the worker in a separate goroutine and captures any error it returns
	go func() {
		errCh <- worker.Start(stopCh)
	}()

	// Give the listener goroutine a brief moment to bind the socket.
	time.Sleep(15 * time.Millisecond)

	raddr, err := net.ResolveUDPAddr("udp4", addr)
	if err != nil {
		t.Fatalf("resolve addr: %v", err)
	}
	sender, err := net.DialUDP("udp4", nil, raddr)
	if err != nil {
		t.Fatalf("dial UDP: %v", err)
	}
	defer sender.Close()

	// 1. Send a Heartbeat (Seq 1) -> should update liveness, NOT enter outCh
	sendTick(t, sender, protocol.Tick{
		VenueID:     1,
		MsgType:     protocol.MsgHeartbeat,
		SeqNum:      1,
		TimestampNs: time.Now().UnixNano(),
	})

	// 2. Send an Incremental Tick (Seq 2) -> should forward to outCh
	expectedTick := protocol.Tick{
		VenueID:     1,
		Side:        protocol.SideBid,
		MsgType:     protocol.MsgIncremental,
		Action:      protocol.ActionAdd,
		SeqNum:      2,
		Price:       295050,
		Qty:         100,
		TimestampNs: time.Now().UnixNano(),
	}
	sendTick(t, sender, expectedTick)

	select {
	case got := <-outCh:
		if got != expectedTick {
			t.Fatalf("tick mismatch: got %+v, want %+v", got, expectedTick)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("timed out waiting for tick on outCh")
	}

	if !worker.IsLive() {
		t.Fatal("expected worker.IsLive() to be true after fresh packets")
	}
	if worker.Stats.Heartbeats.Load() != 1 {
		t.Fatalf("expected 1 heartbeat, got %d", worker.Stats.Heartbeats.Load())
	}
	if worker.Stats.SequenceGaps.Load() != 0 {
		t.Fatalf("expected 0 sequence gaps, got %d", worker.Stats.SequenceGaps.Load())
	}
}

func TestUDPFeedWorker_SequenceGapAndOutOfOrder(t *testing.T) {
	addr := getFreeUDPAddr(t)
	outCh := make(chan protocol.Tick, 16)
	stopCh := make(chan struct{})
	defer close(stopCh)

	worker := NewUDPFeedWorker(FeedConfig{
		VenueID:        2,
		VenueName:      "GAP-EX",
		ListenAddr:     addr,
		StaleThreshold: 200 * time.Millisecond,
	}, outCh)

	go func() {
		_ = worker.Start(stopCh)
	}()
	time.Sleep(15 * time.Millisecond)

	raddr, _ := net.ResolveUDPAddr("udp4", addr)
	sender, err := net.DialUDP("udp4", nil, raddr)
	if err != nil {
		t.Fatalf("dial UDP: %v", err)
	}
	defer sender.Close()

	// Send Seq 1 (valid)
	sendTick(t, sender, protocol.Tick{VenueID: 2, MsgType: protocol.MsgIncremental, SeqNum: 1, Price: 10000, Qty: 50})
	<-outCh

	// Skip Seq 2 & 3, send Seq 4 -> must detect 2 missed packets and mark unhealthy
	sendTick(t, sender, protocol.Tick{VenueID: 2, MsgType: protocol.MsgIncremental, SeqNum: 4, Price: 10005, Qty: 50})
	<-outCh

	// Send late out-of-order Seq 3 -> must be dropped without reaching outCh
	sendTick(t, sender, protocol.Tick{VenueID: 2, MsgType: protocol.MsgIncremental, SeqNum: 3, Price: 10010, Qty: 50})
	time.Sleep(20 * time.Millisecond)

	if gaps := worker.Stats.SequenceGaps.Load(); gaps != 2 {
		t.Fatalf("expected 2 missed packets in SequenceGaps, got %d", gaps)
	}
	if ooo := worker.Stats.OutOfOrderDrops.Load(); ooo != 1 {
		t.Fatalf("expected 1 OutOfOrderDrop, got %d", ooo)
	}
	if worker.Stats.IsHealthy.Load() {
		t.Fatal("expected IsHealthy to be false after sequence gap")
	}
	if worker.IsLive() {
		t.Fatal("expected IsLive() to be false when venue has unresolved sequence gap")
	}
}

func TestUDPFeedWorker_StaleHeartbeatWatchdog(t *testing.T) {
	addr := getFreeUDPAddr(t)
	outCh := make(chan protocol.Tick, 16)
	stopCh := make(chan struct{})
	defer close(stopCh)

	worker := NewUDPFeedWorker(FeedConfig{
		VenueID:        3,
		VenueName:      "STALE-EX",
		ListenAddr:     addr,
		StaleThreshold: 30 * time.Millisecond,
	}, outCh)

	go func() {
		_ = worker.Start(stopCh)
	}()
	time.Sleep(15 * time.Millisecond)

	raddr, _ := net.ResolveUDPAddr("udp4", addr)
	sender, err := net.DialUDP("udp4", nil, raddr)
	if err != nil {
		t.Fatalf("dial UDP: %v", err)
	}
	defer sender.Close()

	sendTick(t, sender, protocol.Tick{VenueID: 3, MsgType: protocol.MsgHeartbeat, SeqNum: 1})
	time.Sleep(10 * time.Millisecond)

	if !worker.IsLive() {
		t.Fatal("expected venue to be live immediately after heartbeat")
	}

	// Wait past StaleThreshold without sending further packets
	time.Sleep(35 * time.Millisecond)

	if worker.IsLive() {
		t.Fatal("expected venue to become stale (IsLive() == false) after StaleThreshold")
	}
}
