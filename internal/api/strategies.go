package api

import (
	"encoding/json"
	"net/http"

	"github.com/Rachit23110261/aegis-sor.git/internal/store"
)

type StrategyHandler struct {
	store *store.PostgresStore
}

func NewStrategyHandler(st *store.PostgresStore) *StrategyHandler {
	return &StrategyHandler{store: st}
}

// RegisterRoutes mounts auth, strategy catalog/CRUD, and leaderboard endpoints onto mux.
func RegisterRoutes(mux *http.ServeMux, auth *AuthHandler, strat *StrategyHandler, wrap func(http.HandlerFunc) http.HandlerFunc) {
	// Auth endpoints
	mux.HandleFunc("POST /api/auth/google", wrap(auth.HandleGoogleLogin))
	mux.HandleFunc("GET /api/auth/me", wrap(auth.RequireAuth(auth.HandleMe)))
	mux.HandleFunc("POST /api/auth/logout", wrap(auth.HandleLogout))

	// Strategy catalog & immutable version CRUD
	mux.HandleFunc("GET /api/strategies/catalog", wrap(auth.RequireAuth(strat.HandleGetCatalog)))
	mux.HandleFunc("POST /api/strategies", wrap(auth.RequireAuth(strat.HandleCreateStrategy)))
	mux.HandleFunc("POST /api/strategies/{id}/versions", wrap(auth.RequireAuth(strat.HandleCreateVersion)))
	mux.HandleFunc("PATCH /api/strategies/{id}", wrap(auth.RequireAuth(strat.HandleUpdateMeta)))
	mux.HandleFunc("POST /api/strategies/{id}/champion", wrap(auth.RequireAuth(strat.HandleSetChampion)))
	mux.HandleFunc("DELETE /api/strategies/{id}", wrap(auth.RequireAuth(strat.HandleDeleteStrategy)))
}

func (h *StrategyHandler) HandleGetCatalog(w http.ResponseWriter, r *http.Request) {
	user, _ := UserFromContext(r.Context())
	catalog, err := h.store.GetStrategyCatalog(r.Context(), user.ID)
	if err != nil {
		mapStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, catalog)
}

func (h *StrategyHandler) HandleCreateStrategy(w http.ResponseWriter, r *http.Request) {
	user, _ := UserFromContext(r.Context())

	var req struct {
		Name                string            `json:"name"`
		Description         string            `json:"description"`
		IsShareable         bool              `json:"isShareable"`
		DSLSource           json.RawMessage   `json:"dslSource"`
		ParamSchema         []store.ParamSpec `json:"paramSchema"`
		IsLiquidityProvider bool              `json:"isLiquidityProvider"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}

	created, err := h.store.CreateStrategy(
		r.Context(),
		user.ID,
		req.Name,
		req.Description,
		req.IsShareable,
		req.DSLSource,
		req.ParamSchema,
		req.IsLiquidityProvider,
	)
	if err != nil {
		mapStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (h *StrategyHandler) HandleCreateVersion(w http.ResponseWriter, r *http.Request) {
	user, _ := UserFromContext(r.Context())
	strategyID := r.PathValue("id")

	var req struct {
		DSLSource           json.RawMessage   `json:"dslSource"`
		ParamSchema         []store.ParamSpec `json:"paramSchema"`
		IsLiquidityProvider bool              `json:"isLiquidityProvider"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}

	ver, err := h.store.CreateStrategyVersion(
		r.Context(),
		user.ID,
		strategyID,
		req.DSLSource,
		req.ParamSchema,
		req.IsLiquidityProvider,
	)
	if err != nil {
		mapStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, ver)
}

func (h *StrategyHandler) HandleUpdateMeta(w http.ResponseWriter, r *http.Request) {
	user, _ := UserFromContext(r.Context())
	strategyID := r.PathValue("id")

	var req struct {
		Name        *string `json:"name"`
		Description *string `json:"description"`
		IsShareable *bool   `json:"isShareable"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}

	if err := h.store.UpdateStrategyMeta(r.Context(), user.ID, strategyID, req.Name, req.Description, req.IsShareable); err != nil {
		mapStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"updated": true})
}

func (h *StrategyHandler) HandleSetChampion(w http.ResponseWriter, r *http.Request) {
	user, _ := UserFromContext(r.Context())
	strategyID := r.PathValue("id")

	var req struct {
		VersionID string `json:"versionId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.VersionID == "" {
		writeJSONError(w, http.StatusBadRequest, "missing versionId")
		return
	}

	if err := h.store.SetChampionVersion(r.Context(), user.ID, strategyID, req.VersionID); err != nil {
		mapStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"championVersionId": req.VersionID})
}

func (h *StrategyHandler) HandleDeleteStrategy(w http.ResponseWriter, r *http.Request) {
	user, _ := UserFromContext(r.Context())
	strategyID := r.PathValue("id")

	if err := h.store.DeleteStrategy(r.Context(), user.ID, strategyID); err != nil {
		mapStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}
