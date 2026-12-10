package api

import (
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/Rachit23110261/aegis-sor.git/internal/agents"
	"github.com/Rachit23110261/aegis-sor.git/internal/store"
)

type LeaderboardHandler struct {
	store         *store.PostgresStore
	devAuthBypass bool
	cooldownHours int
}

func NewLeaderboardHandler(pgStore *store.PostgresStore, devAuthBypass bool) *LeaderboardHandler {
	cd := 0
	if raw := strings.TrimSpace(os.Getenv("LEADERBOARD_REPLACE_COOLDOWN_HOURS")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed >= 0 {
			cd = parsed
		}
	}
	return &LeaderboardHandler{
		store:         pgStore,
		devAuthBypass: devAuthBypass,
		cooldownHours: cd,
	}
}

func (h *LeaderboardHandler) RegisterRoutes(mux *http.ServeMux, wrap func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("/api/leaderboard", wrap(h.handleGetLeaderboard))
	mux.HandleFunc("/api/leaderboard/submit", wrap(h.handleSubmitFrozen))
	mux.HandleFunc("/api/leaderboard/withdraw", wrap(h.handleWithdraw))
	mux.HandleFunc("/api/strategies/fork", wrap(h.handleForkStrategy))
}

func (h *LeaderboardHandler) callerUserID(r *http.Request) string {
	if cookie, err := r.Cookie("aegis_session"); err == nil && cookie.Value != "" {
		if u, err := h.store.GetUserBySessionToken(r.Context(), cookie.Value); err == nil && u != nil {
			return u.ID
		}
	}
	if h.devAuthBypass {
		if c, err := r.Cookie("aegis_dev_logged_out"); err == nil && c.Value == "1" {
			return ""
		}
		if u, err := h.store.EnsureDevUser(r.Context()); err == nil && u != nil {
			return u.ID
		}
	}
	return ""
}

// handleGetLeaderboard reads strictly from the latest PUBLISHED daily evaluation run.
func (h *LeaderboardHandler) handleGetLeaderboard(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	uid := h.callerUserID(r)
	sortBy := r.URL.Query().Get("sort")

	latestRun, entries, err := h.store.GetPublishedLeaderboard(r.Context(), uid, sortBy)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	activeSub, history, err := h.store.GetUserSubmissionState(r.Context(), uid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"latestRun":           latestRun,
		"entries":             entries,
		"myActiveSubmission":  activeSub,
		"mySubmissionHistory": history,
		"cooldownHours":       h.cooldownHours,
	})
}

// handleSubmitFrozen freezes an immutable 1-Strategy + 1-Agent snapshot into the append-only ledger.
func (h *LeaderboardHandler) handleSubmitFrozen(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	uid := h.callerUserID(r)
	if uid == "" {
		http.Error(w, "sign in required to submit to the leaderboard", http.StatusUnauthorized)
		return
	}

	var req struct {
		StrategyID       string                              `json:"strategyId"`
		VersionID        string                              `json:"versionId"`
		AgentCount       int                                 `json:"agentCount"`
		MinCapitalRupees float64                             `json:"minCapitalRupees"`
		MaxCapitalRupees float64                             `json:"maxCapitalRupees"`
		AgentParams      map[string]store.ParamRangeOverride `json:"agentParams"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON payload", http.StatusBadRequest)
		return
	}

	if strings.TrimSpace(req.StrategyID) == "" || strings.TrimSpace(req.VersionID) == "" {
		http.Error(w, "strategyId and versionId are required", http.StatusBadRequest)
		return
	}
	if req.AgentCount < 1 || req.AgentCount > 100 {
		http.Error(w, "agentCount must be between 1 and 100 for standardized arena evaluation", http.StatusBadRequest)
		return
	}
	if req.MinCapitalRupees < 10_000 || req.MaxCapitalRupees < req.MinCapitalRupees || req.MaxCapitalRupees > 10_000_000 {
		http.Error(w, "capital bounds must be between ₹10,000 and ₹1,00,00,000", http.StatusBadRequest)
		return
	}

	// Pre-validate that the caller's strategy compiles cleanly before locking their active slot
	ver, strat, err := h.store.ResolveExecutableVersion(r.Context(), uid, req.VersionID, "own")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if _, err := agents.CompileCustomStrategy(agents.CustomStrategyDefinition{
		VersionID:           ver.ID,
		StrategyID:          strat.ID,
		StrategyName:        strat.Name,
		VersionNum:          ver.VersionNum,
		DSLSource:           ver.DSLSource,
		ParamSchema:         toAgentBounds(ver.ParamSchema),
		IsLiquidityProvider: ver.IsLiquidityProvider,
	}); err != nil {
		http.Error(w, "strategy compilation failed: "+err.Error(), http.StatusBadRequest)
		return
	}

	rec, err := h.store.SubmitFrozenEntry(
		r.Context(),
		uid,
		strings.TrimSpace(req.StrategyID),
		strings.TrimSpace(req.VersionID),
		req.AgentCount,
		req.MinCapitalRupees,
		req.MaxCapitalRupees,
		req.AgentParams,
		h.cooldownHours,
	)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(rec)
}

func (h *LeaderboardHandler) handleWithdraw(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	uid := h.callerUserID(r)
	if uid == "" {
		http.Error(w, "sign in required", http.StatusUnauthorized)
		return
	}
	if err := h.store.WithdrawActiveSubmission(r.Context(), uid); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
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
		SubmissionID string `json:"submissionId"`
		CustomName   string `json:"customName"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	newStratID, newVerID, err := h.store.ForkSubmissionAsBlackBox(
		r.Context(),
		uid,
		strings.TrimSpace(req.SubmissionID),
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
