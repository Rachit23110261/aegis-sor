package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/Rachit23110261/aegis-sor.git/internal/benchmark"
	"github.com/Rachit23110261/aegis-sor.git/internal/store"
)

type LeaderboardHandler struct {
	store         *store.PostgresStore
	runner        *benchmark.Runner
	devAuthBypass bool
}

func NewLeaderboardHandler(pgStore *store.PostgresStore, runner *benchmark.Runner, devAuthBypass bool) *LeaderboardHandler {
	return &LeaderboardHandler{
		store:         pgStore,
		runner:        runner,
		devAuthBypass: devAuthBypass,
	}
}

func (h *LeaderboardHandler) RegisterRoutes(mux *http.ServeMux, wrap func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("/api/leaderboard", wrap(h.handleGetLeaderboard))
	mux.HandleFunc("/api/leaderboard/benchmark", wrap(h.handleTriggerBenchmark))
	mux.HandleFunc("/api/strategies/fork", wrap(h.handleForkStrategy))
}

func (h *LeaderboardHandler) callerUserID(r *http.Request) string {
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

func (h *LeaderboardHandler) handleGetLeaderboard(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	uid := h.callerUserID(r)
	sortBy := r.URL.Query().Get("sort")

	entries, err := h.store.ListLeaderboard(r.Context(), uid, sortBy)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if entries == nil {
		entries = []store.LeaderboardRow{}
	}

	jobs := h.runner.ActiveJobsForUser(uid)
	if jobs == nil {
		jobs = []*benchmark.BenchmarkJob{}
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"entries": entries,
		"jobs":    jobs,
	})
}

func (h *LeaderboardHandler) handleTriggerBenchmark(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	uid := h.callerUserID(r)
	if uid == "" {
		http.Error(w, "sign in required to submit strategies to the leaderboard", http.StatusUnauthorized)
		return
	}

	var req struct {
		StrategyID   string `json:"strategyId"`
		VersionID    string `json:"versionId"`
		StrategyName string `json:"strategyName"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.StrategyID) == "" || strings.TrimSpace(req.VersionID) == "" {
		http.Error(w, "strategyId and versionId are required", http.StatusBadRequest)
		return
	}

	job, err := h.runner.Submit(uid, req.StrategyID, req.VersionID, req.StrategyName)
	if err != nil {
		http.Error(w, err.Error(), http.StatusTooManyRequests)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(job)
}

func (h *LeaderboardHandler) handleForkStrategy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	uid := h.callerUserID(r)
	if uid == "" {
		http.Error(w, "sign in required to fork strategies", http.StatusUnauthorized)
		return
	}

	var req struct {
		SourceStrategyID string `json:"sourceStrategyId"`
		CustomName       string `json:"customName"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	newStratID, newVerID, err := h.store.ForkStrategyAsBlackBox(
		r.Context(),
		uid,
		strings.TrimSpace(req.SourceStrategyID),
		strings.TrimSpace(req.CustomName),
	)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"strategyId":   newStratID,
		"versionId":    newVerID,
		"isCodeHidden": true,
	})
}
