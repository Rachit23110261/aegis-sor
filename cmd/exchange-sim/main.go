package main

import (
	"flag"
	"fmt"
	"log"
	"math/rand"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/Rachit23110261/aegis-sor.git/internal/protocol"
)

type VenueConfig struct {
	ID           uint8
	Name         string
	TargetAddr   string
	TickInterval time.Duration
	DropRate     float64 // 0.0 to 1.0
	IntialPrice  int64   // in paise, e.g., 295000 for ₹2950.00
	TickSize     int64   // in paise, e.g., 5 for 5-paise tick size
	MinPrice     int64   // in paise, e.g., 290000 for ₹2900.00
}

// what we are doing here is simulating a venue that sends ticks over UDP to a target address.
// Each venue has its own configuration, including the ID, name, target address, tick interval,
// drop rate, initial price, tick size, and minimum price. The `runVenue` function handles the
// logic for sending ticks and heartbeats at specified intervals while also simulating packet
// loss based on the configured drop rate.
func runVenue(cfg VenueConfig, stopCh <-chan struct{}, wg *sync.WaitGroup) {
	defer wg.Done()

	raddr, err := net.ResolveUDPAddr("udp4", cfg.TargetAddr)
	if err != nil {
		log.Fatalf("[Venue %d] failed to resolve addr %s: %v", cfg.ID, cfg.TargetAddr, err)
	}

	conn, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		log.Fatalf("[Venue %d] failed to dial UDP %s: %v", cfg.ID, cfg.TargetAddr, err)
	}
	defer conn.Close()

	// Seed the random number generator with a combination of current time and venue ID to ensure different sequences for each venue
	rng := rand.New(rand.NewSource(time.Now().UnixNano() + int64(cfg.ID)*1000))

	// Base reference price in paise: ₹2950.00 = 295000 (5-paise tick size)
	midPrice := cfg.IntialPrice
	var seqNum uint64 = 0
	var buf [protocol.TickSize]byte

	tickTicker := time.NewTicker(cfg.TickInterval)
	hbTicker := time.NewTicker(10 * time.Millisecond)
	defer tickTicker.Stop()
	defer hbTicker.Stop()

	log.Printf("[Venue %d - %s] broadcasting UDP ticks to %s every %v (dropRate=%.2f%%)",
		cfg.ID, cfg.Name, cfg.TargetAddr, cfg.TickInterval, cfg.DropRate*100)

	for {
		select {
		// stop signal received, exit the loop
		case <-stopCh:
			log.Printf("[Venue %d - %s] stopped at seq=%d", cfg.ID, cfg.Name, seqNum)
			return
		// heartbeat ticker
		// why do we send heartbeats?
		//  Heartbeats are sent to indicate that the venue is still alive and to maintain
		// the connection with the receiver. They help in detecting if the connection is lost
		//  or if there are any issues with the data flow.
		case <-hbTicker.C:
			seqNum++
			hb := protocol.Tick{
				VenueID:     cfg.ID,
				MsgType:     protocol.MsgHeartbeat,
				SeqNum:      seqNum,
				TimestampNs: time.Now().UnixNano(),
			}
			if err := hb.EncodeTick(buf[:]); err == nil {
				_, _ = conn.Write(buf[:])
			}
			// why do we send ticks?
			// Ticks are sent to provide market data updates, such as price changes, order book updates,
			// and trade executions. They allow the receiver to stay informed about the current state of the market.
		case <-tickTicker.C:
			seqNum++

			// Simulate intentional packet loss if configured (for testing FR-2 gap detection)
			if cfg.DropRate > 0 && rng.Float64() < cfg.DropRate {
				continue
			}

			// Random walk midPrice by -5, 0, or +5 paise
			midPrice += int64(rng.Intn(3)-1) * 5

			side := uint8(rng.Intn(2)) // 0 = Bid, 1 = Ask
			spreadOffset := int64(rng.Intn(4)+1) * 5
			var price int64
			if side == protocol.SideBid {
				price = midPrice - spreadOffset
			} else {
				price = midPrice + spreadOffset
			}

			// Weighted action: 50% Update, 35% Add, 15% Cancel
			roll := rng.Intn(100)
			var action uint8
			var qty uint64
			switch {
			case roll < 50:
				action = protocol.ActionUpdate
				qty = uint64((rng.Intn(20) + 1) * 25) // 25-500
			case roll < 85:
				action = protocol.ActionAdd
				qty = uint64((rng.Intn(20) + 1) * 25)
			default:
				action = protocol.ActionCancel
				qty = 0
			}

			tick := protocol.Tick{
				VenueID:     cfg.ID,
				Side:        side,
				MsgType:     protocol.MsgIncremental,
				Action:      action,
				SeqNum:      seqNum,
				Price:       price,
				Qty:         qty,
				TimestampNs: time.Now().UnixNano(),
			}

			if err := tick.EncodeTick(buf[:]); err == nil {
				_, _ = conn.Write(buf[:])
			}
		}
	}
}

func main() {
	dropRate := flag.Float64("drop", 0.0, "Simulated packet drop probability (e.g., 0.01 for 1% drops)")
	initPrice := flag.Int64("price", 295000, "Initial mid price in paise (295000 = ₹2950.00)")
	tickSize := flag.Int64("tick", 5, "Minimum price increment in paise")
	flag.Parse()

	venues := []VenueConfig{
		{ID: 1, Name: "FAST-EX", TargetAddr: "127.0.0.1:9001", TickInterval: 2 * time.Millisecond, DropRate: *dropRate, IntialPrice: *initPrice, TickSize: *tickSize, MinPrice: 290000},
		{ID: 2, Name: "NSE-SIM", TargetAddr: "127.0.0.1:9002", TickInterval: 5 * time.Millisecond, DropRate: *dropRate, IntialPrice: *initPrice, TickSize: *tickSize, MinPrice: 290000},
		{ID: 3, Name: "BSE-SIM", TargetAddr: "127.0.0.1:9003", TickInterval: 10 * time.Millisecond, DropRate: *dropRate, IntialPrice: *initPrice, TickSize: *tickSize, MinPrice: 290000},
	}

	stopCh := make(chan struct{})
	var wg sync.WaitGroup

	for _, v := range venues {
		wg.Add(1)
		go runVenue(v, stopCh, &wg)
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	<-sigCh

	fmt.Println("\nShutting down exchange simulator...")
	close(stopCh)
	wg.Wait()
}
