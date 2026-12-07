package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Rachit23110261/aegis-sor.git/internal/agents"
	"github.com/Rachit23110261/aegis-sor.git/internal/store"
)

type Server struct {
	store          *store.PostgresStore
	googleClientID string
	devAuthBypass  bool
	httpClient     *http.Client
}

func NewServer(pgStore *store.PostgresStore, googleClientID string, devAuthBypass bool) *Server {
	cid := strings.TrimSpace(googleClientID)
	if cid == "" {
		cid = loadGoogleClientIDFromEnvFiles()
	}
	return &Server{
		store:          pgStore,
		googleClientID: cid,
		devAuthBypass:  devAuthBypass,
		httpClient:     &http.Client{Timeout: 8 * time.Second},
	}
}

func loadGoogleClientIDFromEnvFiles() string {
	for _, rel := range []string{".env", filepath.Join("web", ".env.local")} {
		data, err := os.ReadFile(rel)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			for _, prefix := range []string{"GOOGLE_CLIENT_ID=", "VITE_GOOGLE_CLIENT_ID="} {
				if strings.HasPrefix(line, prefix) {
					val := strings.TrimSpace(strings.TrimPrefix(line, prefix))
					val = strings.Trim(val, `"'`)
					if val != "" {
						return val
					}
				}
			}
		}
	}
	return ""
}

func (s *Server) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/auth/google", s.handleGoogleAuth)
	mux.HandleFunc("/api/auth/dev-login", s.handleDevLogin)
	mux.HandleFunc("/api/auth/me", s.handleAuthMe)
	mux.HandleFunc("/api/auth/logout", s.handleLogout)

	mux.HandleFunc("/api/strategies/catalog", s.handleStrategyCatalog)
	mux.HandleFunc("/api/strategies", s.handleStrategiesRoot)
	mux.HandleFunc("/api/strategies/", s.handleStrategySubroutes)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (s *Server) currentUser(r *http.Request) *store.User {
	if s.store == nil {
		return nil
	}
	if c, err := r.Cookie("aegis_session"); err == nil && c.Value != "" {
		if u, err := s.store.GetUserBySessionToken(r.Context(), c.Value); err == nil && u != nil {
			return u
		}
	}
	if s.devAuthBypass {
		if c, err := r.Cookie("aegis_dev_logged_out"); err == nil && c.Value == "1" {
			return nil
		}
		if u, err := s.store.EnsureDevUser(r.Context()); err == nil && u != nil {
			return u
		}
	}
	return nil
}

// ============================================================================
// Auth Handlers
// ============================================================================

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	u := s.currentUser(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"user":               u,
		"googleClientId":     s.googleClientID,
		"devBypassAvailable": s.devAuthBypass,
	})
}

func (s *Server) handleDevLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.devAuthBypass || s.store == nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "dev auth bypass is disabled"})
		return
	}
	u, err := s.store.EnsureDevUser(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	sessionToken, err := s.store.CreateSession(r.Context(), u.ID, 7*24*time.Hour)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "aegis_dev_logged_out",
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     "aegis_session",
		Value:    sessionToken,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil,
		MaxAge:   7 * 24 * 3600,
	})
	writeJSON(w, http.StatusOK, map[string]any{"user": u})
}

func (s *Server) handleGoogleAuth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database not connected"})
		return
	}
	if s.googleClientID == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "GOOGLE_CLIENT_ID is not configured on the Go server",
		})
		return
	}

	var req struct {
		Credential string `json:"credential"`
		IDToken    string `json:"idToken"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	rawToken := strings.TrimSpace(req.Credential)
	if rawToken == "" {
		rawToken = strings.TrimSpace(req.IDToken)
	}
	if rawToken == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing Google credential token"})
		return
	}

	verifyURL := "https://oauth2.googleapis.com/tokeninfo?id_token=" + rawToken
	resp, err := s.httpClient.Get(verifyURL)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "failed to reach Google token verifier"})
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or expired Google ID token"})
		return
	}

	var claims struct {
		Aud           string `json:"aud"`
		Sub           string `json:"sub"`
		Email         string `json:"email"`
		EmailVerified string `json:"email_verified"`
		Name          string `json:"name"`
		Picture       string `json:"picture"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&claims); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "malformed Google tokeninfo response"})
		return
	}
	if claims.Aud != s.googleClientID {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Google token audience mismatch"})
		return
	}

	user, err := s.store.UpsertGoogleUser(r.Context(), claims.Sub, claims.Email, claims.Name, claims.Picture)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	sessionToken, err := s.store.CreateSession(r.Context(), user.ID, 7*24*time.Hour)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     "aegis_dev_logged_out",
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     "aegis_session",
		Value:    sessionToken,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil,
		MaxAge:   7 * 24 * 3600,
	})

	writeJSON(w, http.StatusOK, map[string]any{"user": user})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.store != nil {
		if c, err := r.Cookie("aegis_session"); err == nil && c.Value != "" {
			_ = s.store.DeleteSession(r.Context(), c.Value)
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "aegis_session",
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	if s.devAuthBypass {
		http.SetCookie(w, &http.Cookie{
			Name:     "aegis_dev_logged_out",
			Value:    "1",
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			MaxAge:   7 * 24 * 3600,
		})
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ============================================================================
// Strategy Catalog & AegisScript CRUD Handlers
// ============================================================================

func maskSealedCatalog(cat any) any {
	raw, err := json.Marshal(cat)
	if err != nil {
		return cat
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return cat
	}

	sealedCode := map[string]any{
		"language": "sealed",
		"code":     "# [SEALED BLACK-BOX FORK — SOURCE CODE HIDDEN BY AUTHOR]",
	}

	if mine, ok := payload["mine"].([]any); ok {
		for _, item := range mine {
			strat, ok := item.(map[string]any)
			if !ok {
				continue
			}
			hidden, _ := strat["isCodeHidden"].(bool)
			if !hidden {
				continue
			}
			if versions, ok := strat["versions"].([]any); ok {
				for _, v := range versions {
					if verMap, ok := v.(map[string]any); ok {
						verMap["dslSource"] = sealedCode
					}
				}
			}
		}
	}

	if opps, ok := payload["blackboxOpponents"].([]any); ok {
		for _, item := range opps {
			if oppMap, ok := item.(map[string]any); ok {
				delete(oppMap, "dslSource")
			}
		}
	}

	return payload
}

func (s *Server) handleStrategyCatalog(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	u := s.currentUser(r)
	if u == nil || s.store == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"builtin":           agents.ListRegisteredStrategies(),
			"mine":              []any{},
			"blackboxOpponents": []any{},
		})
		return
	}

	cat, err := s.store.GetStrategyCatalog(r.Context(), u.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, maskSealedCatalog(cat))
}

func (s *Server) handleStrategiesRoot(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, agents.ListRegisteredStrategies())

	case http.MethodPost:
		u := s.currentUser(r)
		if u == nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "sign in required"})
			return
		}
		var req struct {
			Name                string            `json:"name"`
			Description         string            `json:"description"`
			IsShareable         bool              `json:"isShareable"`
			IsLiquidityProvider bool              `json:"isLiquidityProvider"`
			ParamSchema         []store.ParamSpec `json:"paramSchema"`
			DSLSource           json.RawMessage   `json:"dslSource"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON payload"})
			return
		}

		compiled, err := agents.CompileCustomStrategy(agents.CustomStrategyDefinition{
			StrategyName:        req.Name,
			DSLSource:           req.DSLSource,
			ParamSchema:         toAgentBounds(req.ParamSchema),
			IsLiquidityProvider: req.IsLiquidityProvider,
		})
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}

		extractedSchema := fromAgentBounds(compiled.Definition.ParamSchema)
		created, err := s.store.CreateStrategy(
			r.Context(),
			u.ID,
			req.Name,
			req.Description,
			req.IsShareable,
			req.DSLSource,
			extractedSchema,
			req.IsLiquidityProvider,
		)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, created)

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleStrategySubroutes(w http.ResponseWriter, r *http.Request) {
	u := s.currentUser(r)
	if u == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "sign in required"})
		return
	}

	rest := strings.TrimPrefix(r.URL.Path, "/api/strategies/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	strategyID := parts[0]

	if len(parts) == 1 {
		switch r.Method {
		case http.MethodPatch:
			var req struct {
				Name        *string `json:"name"`
				Description *string `json:"description"`
				IsShareable *bool   `json:"isShareable"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
				return
			}
			if err := s.store.UpdateStrategyMeta(r.Context(), u.ID, strategyID, req.Name, req.Description, req.IsShareable); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})

		case http.MethodDelete:
			if err := s.store.DeleteStrategy(r.Context(), u.ID, strategyID); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})

		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
		return
	}

	if len(parts) == 2 && parts[1] == "versions" && r.Method == http.MethodPost {
		// Prevent editing or adding versions to a code-sealed black-box fork
		if cat, err := s.store.GetStrategyCatalog(r.Context(), u.ID); err == nil {
			if masked, ok := maskSealedCatalog(cat).(map[string]any); ok {
				if mine, ok := masked["mine"].([]any); ok {
					for _, item := range mine {
						if sm, ok := item.(map[string]any); ok && sm["id"] == strategyID {
							if hidden, _ := sm["isCodeHidden"].(bool); hidden {
								writeJSON(w, http.StatusForbidden, map[string]string{
									"error": "cannot modify source code of a sealed black-box fork",
								})
								return
							}
						}
					}
				}
			}
		}

		var req struct {
			IsLiquidityProvider bool              `json:"isLiquidityProvider"`
			ParamSchema         []store.ParamSpec `json:"paramSchema"`
			DSLSource           json.RawMessage   `json:"dslSource"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
			return
		}

		compiled, err := agents.CompileCustomStrategy(agents.CustomStrategyDefinition{
			StrategyID:          strategyID,
			DSLSource:           req.DSLSource,
			ParamSchema:         toAgentBounds(req.ParamSchema),
			IsLiquidityProvider: req.IsLiquidityProvider,
		})
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}

		extractedSchema := fromAgentBounds(compiled.Definition.ParamSchema)
		ver, err := s.store.CreateStrategyVersion(
			r.Context(),
			u.ID,
			strategyID,
			req.DSLSource,
			extractedSchema,
			req.IsLiquidityProvider,
		)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"version": ver})
		return
	}

	if len(parts) == 2 && parts[1] == "champion" && r.Method == http.MethodPost {
		var req struct {
			VersionID string `json:"versionId"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
			return
		}
		if err := s.store.SetChampionVersion(r.Context(), u.ID, strategyID, req.VersionID); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}

	http.Error(w, fmt.Sprintf("unknown subroute %q", rest), http.StatusNotFound)
}

func toAgentBounds(in []store.ParamSpec) []agents.DSLParamBound {
	out := make([]agents.DSLParamBound, len(in))
	for i, p := range in {
		out[i] = agents.DSLParamBound{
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
	return out
}

func fromAgentBounds(in []agents.DSLParamBound) []store.ParamSpec {
	out := make([]store.ParamSpec, len(in))
	for i, p := range in {
		out[i] = store.ParamSpec{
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
	return out
}
