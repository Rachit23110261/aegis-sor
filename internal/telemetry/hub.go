package telemetry

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Rachit23110261/aegis-sor.git/internal/agents"
	"github.com/Rachit23110261/aegis-sor.git/internal/orderbook"
	"github.com/Rachit23110261/aegis-sor.git/internal/router"
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11" // RFC 6455 WebSocket GUID

// CohortMetrics summarizes live performance for a single agent strategy cohort.
type CohortMetrics struct {
	Name         string  `json:"name"`
	AgentCount   int     `json:"agentCount"`
	TotalPnL     float64 `json:"totalPnlRupees"`
	NetInventory int64   `json:"netInventory"`
	TotalCash    float64 `json:"totalCashRupees"`
}

// TickTelemetry is the real-time JSON frame streamed over WebSocket to the UI.
type TickTelemetry struct {
	TimestampMs int64                         `json:"timestampMs"`
	Tick        uint64                        `json:"tick"`
	TotalTicks  uint64                        `json:"totalTicks"`
	Running     bool                          `json:"running"`
	Paused      bool                          `json:"paused"`
	KillSwitch  bool                          `json:"killSwitch"`
	ReferenceP0 float64                       `json:"referenceP0"`
	MidPrice    float64                       `json:"midPrice"`
	BestBid     float64                       `json:"bestBid"`
	BestBidVnu  uint8                         `json:"bestBidVenue"`
	BestAsk     float64                       `json:"bestAsk"`
	BestAskVnu  uint8                         `json:"bestAskVenue"`
	Spread      float64                       `json:"spread"`
	OrdersSent  uint64                        `json:"ordersSent"`
	ReportsRecv uint64                        `json:"reportsRecv"`
	Fills       uint64                        `json:"fills"`
	Volume      uint64                        `json:"volume"`
	SORParents  uint64                        `json:"sorParentsRouted"`
	SORChildren uint64                        `json:"sorChildrenSent"`
	RiskChecked uint64                        `json:"riskChecked"`
	RiskRejects uint64                        `json:"riskRejected"`
	Venues      []orderbook.VenueBookSnapshot `json:"venues"`
	Cohorts     []CohortMetrics               `json:"cohorts"`
}

// SimConfig holds user-defined parameters sent from the frontend to launch a simulation run.
type SimConfig struct {
	P0Rupees     float64             `json:"p0Rupees"`
	Cohorts      []agents.CohortSpec `json:"cohorts"`
	TotalTicks   uint64              `json:"totalTicks"`
	TickInterval int                 `json:"tickIntervalMs"`
	Seed         uint64              `json:"seed"`
}

type wsClient struct {
	conn net.Conn
	mu   sync.Mutex
}

func (c *wsClient) writeText(payload []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	_ = c.conn.SetWriteDeadline(time.Now().Add(250 * time.Millisecond))
	n := len(payload)

	var header []byte
	if n <= 125 {
		header = []byte{0x81, byte(n)}
	} else if n <= 65535 {
		header = make([]byte, 4)
		header[0] = 0x81
		header[1] = 126
		binary.BigEndian.PutUint16(header[2:4], uint16(n))
	} else {
		header = make([]byte, 10)
		header[0] = 0x81
		header[1] = 127
		binary.BigEndian.PutUint64(header[2:10], uint64(n))
	}

	if _, err := c.conn.Write(header); err != nil {
		return err
	}
	_, err := c.conn.Write(payload)
	return err
}

// Hub manages WebSocket clients, caches the latest telemetry frame,
// and coordinates simulation lifecycle & HTTP controls.
type Hub struct {
	book    *orderbook.ConsolidatedBook
	risk    *router.RiskEngine
	paused  atomic.Bool
	running atomic.Bool

	mu      sync.RWMutex
	clients map[*wsClient]struct{}
	latest  []byte

	runMu     sync.Mutex
	cancelRun context.CancelFunc
	onStart   func(ctx context.Context, cfg SimConfig)
}

func NewHub(book *orderbook.ConsolidatedBook, risk *router.RiskEngine) *Hub {
	return &Hub{
		book:    book,
		risk:    risk,
		clients: make(map[*wsClient]struct{}),
	}
}

func (h *Hub) SetStartHandler(fn func(ctx context.Context, cfg SimConfig)) {
	h.runMu.Lock()
	defer h.runMu.Unlock()
	h.onStart = fn
}

func (h *Hub) SetRunning(v bool) {
	h.running.Store(v)
}

func (h *Hub) IsRunning() bool {
	return h.running.Load()
}

func (h *Hub) IsPaused() bool {
	return h.paused.Load()
}

func (h *Hub) ClientCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}

// Publish serializes a TickTelemetry snapshot and broadcasts it to all WebSocket subscribers.
func (h *Hub) Publish(frame TickTelemetry) {
	frame.Running = h.running.Load()
	frame.Paused = h.paused.Load()
	frame.KillSwitch = h.risk.IsKillSwitchActive()

	data, err := json.Marshal(frame)
	if err != nil {
		return
	}

	h.mu.Lock()
	h.latest = data
	snapshot := make([]*wsClient, 0, len(h.clients))
	for c := range h.clients {
		snapshot = append(snapshot, c)
	}
	h.mu.Unlock()

	for _, c := range snapshot {
		if err := c.writeText(data); err != nil {
			h.removeClient(c)
		}
	}
}

func (h *Hub) removeClient(c *wsClient) {
	h.mu.Lock()
	if _, ok := h.clients[c]; ok {
		delete(h.clients, c)
		_ = c.conn.Close()
	}
	h.mu.Unlock()
}

// StartServer starts the HTTP + WebSocket server on addr (e.g., ":8080") in a background goroutine.
func (h *Hub) StartServer(addr string, stopCh <-chan struct{}) *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", h.handleWS)
	mux.HandleFunc("/api/state", h.withCORS(h.handleGetState))
	mux.HandleFunc("/api/control/start", h.withCORS(h.handleStart))
	mux.HandleFunc("/api/control/stop", h.withCORS(h.handleStop))
	mux.HandleFunc("/api/control/pause", h.withCORS(h.handlePause))
	mux.HandleFunc("/api/control/resume", h.withCORS(h.handleResume))
	mux.HandleFunc("/api/control/kill-switch", h.withCORS(h.handleKillSwitch))
	mux.HandleFunc("/api/control/venue", h.withCORS(h.handleVenueToggle))
	mux.HandleFunc("/api/strategies", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(agents.ListRegisteredStrategies())
	})

	srv := &http.Server{
		Addr:    addr,
		Handler: mux,
	}

	go func() {
		<-stopCh
		_ = srv.Close()
	}()

	go func() {
		_ = srv.ListenAndServe()
	}()

	return srv
}

func (h *Hub) withCORS(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next(w, r)
	}
}

// broadcastLatest patches the latest cached JSON frame with live control states
// (running, paused, killSwitch, venue active flags) and broadcasts it immediately.
func (h *Hub) broadcastLatest() {
	h.mu.Lock()
	var frame TickTelemetry
	if len(h.latest) > 0 {
		_ = json.Unmarshal(h.latest, &frame)
	}
	frame.TimestampMs = time.Now().UnixMilli()
	frame.Running = h.running.Load()
	frame.Paused = h.paused.Load()
	frame.KillSwitch = h.risk.IsKillSwitchActive()
	if h.book != nil {
		frame.Venues = h.book.Snapshots()
		nbbo := h.book.GetNBBO()
		frame.BestBid = float64(nbbo.BestBid.Price) / 100.0
		frame.BestBidVnu = nbbo.BestBid.VenueID
		frame.BestAsk = float64(nbbo.BestAsk.Price) / 100.0
		frame.BestAskVnu = nbbo.BestAsk.VenueID
		frame.Spread = float64(nbbo.Spread) / 100.0
		if nbbo.BestBid.Price > 0 && nbbo.BestAsk.Price > 0 {
			frame.MidPrice = float64(nbbo.BestBid.Price+nbbo.BestAsk.Price) / 200.0
		}
	}

	data, err := json.Marshal(frame)
	if err != nil {
		h.mu.Unlock()
		return
	}
	h.latest = data

	snapshot := make([]*wsClient, 0, len(h.clients))
	for c := range h.clients {
		snapshot = append(snapshot, c)
	}
	h.mu.Unlock()

	for _, c := range snapshot {
		if err := c.writeText(data); err != nil {
			h.removeClient(c)
		}
	}
}

func (h *Hub) handleStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	h.runMu.Lock()
	if h.cancelRun != nil {
		h.cancelRun()
		h.cancelRun = nil
	}
	h.runMu.Unlock()

	h.running.Store(false)
	h.paused.Store(false)
	h.broadcastLatest()

	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"stopped":true}`))
}

func (h *Hub) handlePause(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	h.paused.Store(true)
	h.broadcastLatest()

	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"paused":true}`))
}

func (h *Hub) handleResume(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	h.paused.Store(false)
	h.broadcastLatest()

	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"paused":false}`))
}

func (h *Hub) handleKillSwitch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Active bool `json:"active"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.Active {
		h.risk.TriggerKillSwitch()
	} else {
		h.risk.ResetKillSwitch()
	}
	h.broadcastLatest()

	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprintf(w, `{"killSwitch":%v}`, req.Active)
}

func (h *Hub) handleVenueToggle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		VenueID uint8 `json:"venueId"`
		Active  bool  `json:"active"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.book.SetVenueActive(req.VenueID, req.Active)
	h.broadcastLatest()

	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprintf(w, `{"venueId":%d,"active":%v}`, req.VenueID, req.Active)
}

func (h *Hub) handleGetState(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	h.mu.RLock()
	data := h.latest
	h.mu.RUnlock()
	if len(data) == 0 {
		_, _ = w.Write([]byte(`{"status":"initializing"}`))
		return
	}
	_, _ = w.Write(data)
}

func (h *Hub) handleStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	cfg := SimConfig{
		P0Rupees:     2500.0,
		Cohorts:      []agents.CohortSpec{},
		TotalTicks:   1000,
		TickInterval: 2,
		Seed:         42,
	}
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if cfg.P0Rupees <= 0 {
		cfg.P0Rupees = 2500.0
	}
	if cfg.TickInterval < 0 {
		cfg.TickInterval = 2
	}

	h.runMu.Lock()
	if h.cancelRun != nil {
		h.cancelRun()
	}
	h.paused.Store(false)
	h.risk.ResetKillSwitch()

	ctx, cancel := context.WithCancel(context.Background())
	h.cancelRun = cancel
	fn := h.onStart
	h.runMu.Unlock()

	if fn != nil {
		go fn(ctx, cfg)
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"started": true, "config": cfg})
}

func (h *Hub) handleWS(w http.ResponseWriter, r *http.Request) {
	key := r.Header.Get("Sec-WebSocket-Key")
	if key == "" {
		http.Error(w, "missing Sec-WebSocket-Key", http.StatusBadRequest)
		return
	}

	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "websocket hijack unsupported", http.StatusInternalServerError)
		return
	}

	conn, brw, err := hj.Hijack()
	if err != nil {
		return
	}

	sum := sha1.Sum([]byte(key + wsGUID))
	accept := base64.StdEncoding.EncodeToString(sum[:])

	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"

	if _, err := brw.WriteString(resp); err != nil {
		_ = conn.Close()
		return
	}
	if err := brw.Flush(); err != nil {
		_ = conn.Close()
		return
	}

	client := &wsClient{conn: conn}
	h.mu.Lock()
	h.clients[client] = struct{}{}
	latest := h.latest
	h.mu.Unlock()

	if len(latest) > 0 {
		_ = client.writeText(latest)
	}

	// Drain client frames until disconnect
	go func() {
		defer h.removeClient(client)
		reader := bufio.NewReader(conn)
		var hdr [2]byte
		for {
			if _, err := reader.Read(hdr[:]); err != nil {
				return
			}
			opcode := hdr[0] & 0x0F
			if opcode == 0x8 { // Close frame
				return
			}
		}
	}()
}
