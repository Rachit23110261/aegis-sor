package telemetry

import (
	"bufio"
	"context"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Rachit23110261/aegis-sor.git/internal/agents"
	"github.com/Rachit23110261/aegis-sor.git/internal/orderbook"
	"github.com/Rachit23110261/aegis-sor.git/internal/router"
	"github.com/Rachit23110261/aegis-sor.git/internal/store"
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11" // RFC 6455 WebSocket GUID

// CohortMetrics summarizes live performance for a single agent strategy cohort.
type CohortMetrics struct {
	Name         string  `json:"name"`
	AgentCount   int     `json:"agentCount"`
	TotalPnL     float64 `json:"totalPnlRupees"`
	NetInventory int64   `json:"netInventory"`
	TotalCash    float64 `json:"totalCashRupees"`
	TotalFees    float64 `json:"totalFeesRupees"`
}

// TickTelemetry is the real-time JSON frame streamed over WebSocket to the UI.
type TickTelemetry struct {
	TimestampMs        int64                         `json:"timestampMs"`
	Tick               uint64                        `json:"tick"`
	TotalTicks         uint64                        `json:"totalTicks"`
	Running            bool                          `json:"running"`
	Paused             bool                          `json:"paused"`
	KillSwitch         bool                          `json:"killSwitch"`
	ReferenceP0        float64                       `json:"referenceP0"`
	MidPrice           float64                       `json:"midPrice"`
	BestBid            float64                       `json:"bestBid"`
	BestBidVnu         uint8                         `json:"bestBidVenue"`
	BestAsk            float64                       `json:"bestAsk"`
	BestAskVnu         uint8                         `json:"bestAskVenue"`
	Spread             float64                       `json:"spread"`
	OrdersSent         uint64                        `json:"ordersSent"`
	ReportsRecv        uint64                        `json:"reportsRecv"`
	Fills              uint64                        `json:"fills"`
	Volume             uint64                        `json:"volume"`
	SORParents         uint64                        `json:"sorParentsRouted"`
	SORChildren        uint64                        `json:"sorChildrenSent"`
	RiskChecked        uint64                        `json:"riskChecked"`
	RiskRejects        uint64                        `json:"riskRejected"`
	Venues             []orderbook.VenueBookSnapshot `json:"venues"`
	TotalFeesCollected float64                       `json:"totalFeesCollectedRupees"`
	MakerFeeBps        float64                       `json:"makerFeeBps"`
	TakerFeeBps        float64                       `json:"takerFeeBps"`
	Cohorts            []CohortMetrics               `json:"cohorts"`
	MarketState        any                           `json:"marketState,omitempty"`
}

type SimConfig struct {
	P0Rupees             float64                                   `json:"p0Rupees"`
	MakerFeeBps          *float64                                  `json:"makerFeeBps,omitempty"`
	TakerFeeBps          *float64                                  `json:"takerFeeBps,omitempty"`
	Cohorts              []agents.CohortSpec                       `json:"cohorts"`
	TotalTicks           uint64                                    `json:"totalTicks"`
	TickInterval         int                                       `json:"tickIntervalMs"`
	Seed                 uint64                                    `json:"seed"`
	CompiledCustomAlphas map[string]*agents.CompiledCustomStrategy `json:"-"`
}

// buildWSFrame encodes a single unmasked server-to-client RFC 6455 frame.
func buildWSFrame(opcode byte, payload []byte) []byte {
	n := len(payload)
	var frame []byte
	if n <= 125 {
		frame = make([]byte, 2+n)
		frame[0] = 0x80 | (opcode & 0x0F)
		frame[1] = byte(n)
		copy(frame[2:], payload)
	} else if n <= 65535 {
		frame = make([]byte, 4+n)
		frame[0] = 0x80 | (opcode & 0x0F)
		frame[1] = 126
		binary.BigEndian.PutUint16(frame[2:4], uint16(n))
		copy(frame[4:], payload)
	} else {
		frame = make([]byte, 10+n)
		frame[0] = 0x80 | (opcode & 0x0F)
		frame[1] = 127
		binary.BigEndian.PutUint64(frame[2:10], uint64(n))
		copy(frame[10:], payload)
	}
	return frame
}

type wsClient struct {
	conn   net.Conn
	sendCh chan []byte
	done   chan struct{}
	once   sync.Once
	mu     sync.Mutex
}

func newWSClient(conn net.Conn) *wsClient {
	return &wsClient{
		conn:   conn,
		sendCh: make(chan []byte, 2),
		done:   make(chan struct{}),
	}
}

func (c *wsClient) close() {
	c.once.Do(func() {
		close(c.done)
		_ = c.conn.Close()
	})
}

func (c *wsClient) writeRaw(frame []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(250 * time.Millisecond))
	_, err := c.conn.Write(frame)
	return err
}

// enqueue pushes a pre-encoded WebSocket frame without blocking the simulation loop.
// If the client lags, the oldest buffered frame is evicted in favor of the latest frame.
func (c *wsClient) enqueue(frame []byte) {
	select {
	case <-c.done:
		return
	default:
	}

	select {
	case c.sendCh <- frame:
	default:
		select {
		case <-c.sendCh:
		default:
		}
		select {
		case c.sendCh <- frame:
		default:
		}
	}
}

type Hub struct {
	book               *orderbook.ConsolidatedBook
	risk               *router.RiskEngine
	store              *store.PostgresStore
	devAuthBypass      bool
	paused             atomic.Bool
	running            atomic.Bool
	leaderboardRunning atomic.Bool

	mu      sync.RWMutex
	clients map[*wsClient]struct{}
	latest  []byte

	runMu     sync.Mutex
	cancelRun context.CancelFunc
	runDone   chan struct{}
	onStart   func(ctx context.Context, cfg SimConfig)
}

func (h *Hub) SetStore(pgStore *store.PostgresStore, devAuthBypass bool) {
	h.store = pgStore
	h.devAuthBypass = devAuthBypass
}

func NewHub(book *orderbook.ConsolidatedBook, risk *router.RiskEngine) *Hub {
	return &Hub{
		book:    book,
		risk:    risk,
		clients: make(map[*wsClient]struct{}),
	}
}

func (h *Hub) resolveCallerUserID(r *http.Request) string {
	if h.store == nil {
		return ""
	}
	if cookie, err := r.Cookie("aegis_session"); err == nil && cookie.Value != "" {
		if u, err := h.store.GetUserBySessionToken(r.Context(), cookie.Value); err == nil && u != nil {
			return u.ID
		}
	}
	if h.devAuthBypass {
		if u, err := h.store.EnsureDevUser(r.Context()); err == nil && u != nil {
			return u.ID
		}
	}
	return ""
}

func (h *Hub) resolveCustomCohorts(
	ctx context.Context,
	callerUserID string,
	cohorts []agents.CohortSpec,
) (map[string]*agents.CompiledCustomStrategy, error) {
	compiledMap := make(map[string]*agents.CompiledCustomStrategy)

	for i := range cohorts {
		verID := strings.TrimSpace(cohorts[i].CustomVersionID)
		if verID == "" {
			continue
		}
		if h.store == nil {
			return nil, fmt.Errorf("custom strategies require PostgreSQL persistence")
		}
		if callerUserID == "" {
			return nil, fmt.Errorf("authentication required to execute custom or black-box strategies")
		}

		compiled, exists := compiledMap[verID]
		if !exists {
			ver, strat, err := h.store.ResolveExecutableVersion(ctx, callerUserID, verID, cohorts[i].Visibility)
			if err != nil {
				return nil, err
			}

			bounds := make([]agents.DSLParamBound, len(ver.ParamSchema))
			for j, p := range ver.ParamSchema {
				bounds[j] = agents.DSLParamBound{
					Key:        p.Key,
					Label:      p.Label,
					Unit:       p.Unit,
					Kind:       p.Kind,
					Step:       p.Step,
					DefaultMin: p.DefaultMin,
					DefaultMax: p.DefaultMax,
					AbsMin:     p.AbsMin,
					AbsMax:     p.AbsMax,
				}
			}

			displayName := strat.Name
			if cohorts[i].Visibility == "blackbox" && strat.OwnerID != callerUserID {
				displayName = "Black-Box Opponent"
			}

			compiled, err = agents.CompileCustomStrategy(agents.CustomStrategyDefinition{
				VersionID:           ver.ID,
				StrategyID:          strat.ID,
				StrategyName:        displayName,
				VersionNum:          ver.VersionNum,
				DSLSource:           ver.DSLSource,
				ParamSchema:         bounds,
				IsLiquidityProvider: ver.IsLiquidityProvider,
			})
			if err != nil {
				return nil, fmt.Errorf("compile strategy %q: %w", strat.Name, err)
			}
			compiledMap[verID] = compiled
		}

		// Black-box isolation: prevent callers from overriding opponent parameters
		if cohorts[i].Visibility == "blackbox" {
			cohorts[i].Params = nil
			if strings.TrimSpace(cohorts[i].Name) == "" {
				cohorts[i].Name = compiled.Definition.StrategyName
			}
		}
	}

	return compiledMap, nil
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

func (h *Hub) broadcastJSON(data []byte) {
	frame := buildWSFrame(0x1, data)

	h.mu.Lock()
	h.latest = data
	for c := range h.clients {
		c.enqueue(frame)
	}
	h.mu.Unlock()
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
	h.broadcastJSON(data)
}

func (h *Hub) removeClient(c *wsClient) {
	h.mu.Lock()
	delete(h.clients, c)
	h.mu.Unlock()
	c.close()
}

// RouteRegistrar allows main.go to attach additional HTTP endpoints using the Hub's CORS middleware.
type RouteRegistrar func(mux *http.ServeMux, wrap func(http.HandlerFunc) http.HandlerFunc)

// StartServer starts the HTTP + WebSocket server on addr (e.g., ":8080") in a background goroutine.
func (h *Hub) StartServer(addr string, stopCh <-chan struct{}, registerExtra RouteRegistrar) *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/health", h.handleHealth)
	mux.HandleFunc("/ws", h.handleWS)
	mux.HandleFunc("/api/state", h.handleGetState)
	mux.HandleFunc("/api/control/start", h.handleStart)
	mux.HandleFunc("/api/control/stop", h.handleStop)
	mux.HandleFunc("/api/control/pause", h.handlePause)
	mux.HandleFunc("/api/control/resume", h.handleResume)
	mux.HandleFunc("/api/control/kill-switch", h.handleKillSwitch)
	mux.HandleFunc("/api/control/venue", h.handleVenueToggle)
	mux.HandleFunc("/api/admin/leaderboard/publish", h.handleLeaderboardPublish)

	if registerExtra != nil {
		registerExtra(mux, h.withCORS)
	}

	srv := &http.Server{
		Addr:    addr,
		Handler: h.withCORSHandler(mux),
	}

	go func() {
		<-stopCh
		h.runMu.Lock()
		if h.cancelRun != nil {
			h.cancelRun()
			h.cancelRun = nil
		}
		h.runMu.Unlock()
		_ = srv.Close()
	}()

	go func() {
		_ = srv.ListenAndServe()
	}()

	return srv
}

func (h *Hub) handleLeaderboardPublish(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	secret := strings.TrimSpace(os.Getenv("ADMIN_CRON_SECRET"))
	authHeader := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if secret == "" || subtle.ConstantTimeCompare([]byte(authHeader), []byte(secret)) != 1 {
		log.Printf("[leaderboard-worker] unauthorized publish attempt (secret_set=%v, got_len=%d, expected_len=%d)", secret != "", len(authHeader), len(secret))
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	var req struct {
		Date  string `json:"date"`
		Force bool   `json:"force"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}

	dateStr := strings.TrimSpace(req.Date)
	if dateStr == "" {
		dateStr = strings.TrimSpace(r.URL.Query().Get("date"))
	}
	if dateStr == "" {
		dateStr = time.Now().UTC().Format("2006-01-02")
	} else if _, err := time.Parse("2006-01-02", dateStr); err != nil {
		http.Error(w, "invalid date format, expected YYYY-MM-DD", http.StatusBadRequest)
		return
	}

	if !h.leaderboardRunning.CompareAndSwap(false, true) {
		http.Error(w, "leaderboard worker already running", http.StatusConflict)
		return
	}

	go func(targetDate string, forceRerun bool) {
		defer h.leaderboardRunning.Store(false)
		debug.FreeOSMemory()
		log.Printf("[leaderboard-worker] starting batch for date=%s force=%v", targetDate, forceRerun)

		args := []string{"--date", targetDate}
		if forceRerun {
			args = append(args, "--force")
		}

		var cmd *exec.Cmd
		if _, err := os.Stat("/app/bin/leaderboard-worker"); err == nil {
			cmd = exec.Command("/app/bin/leaderboard-worker", args...)
		} else {
			goArgs := append([]string{"run", "./cmd/leaderboard-worker"}, args...)
			cmd = exec.Command("go", goArgs...)
		}

		// Cap worker heap at 160MiB so abms-sim + worker + C++ engines stay inside Render's 512MB RAM ceiling
		env := make([]string, 0, len(os.Environ())+1)
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "GOMEMLIMIT=") {
				env = append(env, kv)
			}
		}
		env = append(env, "GOMEMLIMIT=160MiB")
		cmd.Env = env

		// Stream stdout/stderr directly to Render runtime logs in real time
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr

		if err := cmd.Run(); err != nil {
			log.Printf("[leaderboard-worker] date=%s failed: %v", targetDate, err)
			return
		}
		log.Printf("[leaderboard-worker] date=%s completed", targetDate)
	}(dateStr, req.Force)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "started",
		"date":   dateStr,
		"force":  req.Force,
	})
}

func (h *Hub) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write([]byte(`{"status":"ok","service":"clashbook-api"}`))
	}
}

func (h *Hub) withCORS(next http.HandlerFunc) http.HandlerFunc {
	return next
}

func (h *Hub) withCORSHandler(next http.Handler) http.Handler {
	allowedOrigin := strings.TrimRight(os.Getenv("ALLOWED_ORIGIN"), "/")

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		isTrusted := origin == "http://localhost:5173" ||
			origin == "http://localhost:3000" ||
			origin == "http://127.0.0.1:5173" ||
			strings.HasSuffix(origin, ".onrender.com") ||
			(allowedOrigin != "" && origin == allowedOrigin)

		if origin != "" && isTrusted {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Credentials", "true")
		} else {
			w.Header().Set("Access-Control-Allow-Origin", "*")
		}

		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// broadcastLatest patches the latest cached JSON frame with live control states
// (running, paused, killSwitch, venue active flags) and broadcasts it immediately.
func (h *Hub) broadcastLatest() {
	h.mu.RLock()
	prev := h.latest
	h.mu.RUnlock()

	var frame TickTelemetry
	if len(prev) > 0 {
		_ = json.Unmarshal(prev, &frame)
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
		return
	}
	h.broadcastJSON(data)
}

func (h *Hub) handleStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	h.runMu.Lock()
	cancel := h.cancelRun
	done := h.runDone
	h.cancelRun = nil
	h.runMu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}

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
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if math.IsNaN(cfg.P0Rupees) || math.IsInf(cfg.P0Rupees, 0) || cfg.P0Rupees <= 0 {
		cfg.P0Rupees = 2500.0
	}
	if cfg.TickInterval < 0 {
		cfg.TickInterval = 2
	}
	if cfg.MakerFeeBps != nil && (math.IsNaN(*cfg.MakerFeeBps) || math.IsInf(*cfg.MakerFeeBps, 0) || *cfg.MakerFeeBps < 0) {
		zero := 0.0
		cfg.MakerFeeBps = &zero
	}
	if cfg.TakerFeeBps != nil && (math.IsNaN(*cfg.TakerFeeBps) || math.IsInf(*cfg.TakerFeeBps, 0) || *cfg.TakerFeeBps < 0) {
		zero := 0.0
		cfg.TakerFeeBps = &zero
	}
	callerUserID := h.resolveCallerUserID(r)
	compiledCustom, err := h.resolveCustomCohorts(r.Context(), callerUserID, cfg.Cohorts)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	cfg.CompiledCustomAlphas = compiledCustom

	h.runMu.Lock()
	prevCancel := h.cancelRun
	prevDone := h.runDone
	h.cancelRun = nil
	h.runMu.Unlock()

	if prevCancel != nil {
		prevCancel()
	}
	if prevDone != nil {
		select {
		case <-prevDone:
		case <-time.After(2 * time.Second):
		}
	}

	h.runMu.Lock()
	h.paused.Store(false)
	h.risk.ResetKillSwitch()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	h.cancelRun = cancel
	h.runDone = done
	fn := h.onStart
	h.runMu.Unlock()

	if fn != nil {
		go func() {
			defer close(done)
			fn(ctx, cfg)
		}()
	} else {
		close(done)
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

	client := newWSClient(conn)
	h.mu.Lock()
	h.clients[client] = struct{}{}
	latest := h.latest
	h.mu.Unlock()

	if len(latest) > 0 {
		client.enqueue(buildWSFrame(0x1, latest))
	}

	// Dedicated writer goroutine drains outbound frames so stalled browsers never block Publish
	go func() {
		defer h.removeClient(client)
		for {
			select {
			case <-client.done:
				return
			case frame := <-client.sendCh:
				if err := client.writeRaw(frame); err != nil {
					return
				}
			}
		}
	}()

	// RFC 6455 compliant reader loop handling masked control/data frames
	go func() {
		defer h.removeClient(client)
		reader := bufio.NewReader(conn)
		var hdr [2]byte
		for {
			if _, err := io.ReadFull(reader, hdr[:]); err != nil {
				return
			}
			opcode := hdr[0] & 0x0F
			masked := (hdr[1] & 0x80) != 0
			payloadLen := uint64(hdr[1] & 0x7F)

			if payloadLen == 126 {
				var ext [2]byte
				if _, err := io.ReadFull(reader, ext[:]); err != nil {
					return
				}
				payloadLen = uint64(binary.BigEndian.Uint16(ext[:]))
			} else if payloadLen == 127 {
				var ext [8]byte
				if _, err := io.ReadFull(reader, ext[:]); err != nil {
					return
				}
				payloadLen = binary.BigEndian.Uint64(ext[:])
			}

			// Guard against oversized inbound frames
			if payloadLen > 1024*1024 {
				return
			}

			var maskKey [4]byte
			if masked {
				if _, err := io.ReadFull(reader, maskKey[:]); err != nil {
					return
				}
			}

			if opcode == 0x8 { // Close frame
				_ = client.writeRaw(buildWSFrame(0x8, nil))
				return
			}

			if opcode == 0x9 { // Ping frame -> reply with unmasked Pong
				var pingPayload []byte
				if payloadLen > 0 {
					pingPayload = make([]byte, payloadLen)
					if _, err := io.ReadFull(reader, pingPayload); err != nil {
						return
					}
					if masked {
						for i := range pingPayload {
							pingPayload[i] ^= maskKey[i%4]
						}
					}
				}
				client.enqueue(buildWSFrame(0xA, pingPayload))
				continue
			}

			if payloadLen > 0 {
				if _, err := io.CopyN(io.Discard, reader, int64(payloadLen)); err != nil {
					return
				}
			}
		}
	}()
}
