package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Rachit23110261/aegis-sor.git/internal/store"
	"google.golang.org/api/idtoken"
)

const (
	sessionCookieName = "aegis_session"
	sessionTTL        = 14 * 24 * time.Hour
)

type ctxKey string

const userCtxKey ctxKey = "auth_user"

func UserFromContext(ctx context.Context) (*store.User, bool) {
	u, ok := ctx.Value(userCtxKey).(*store.User)
	return u, ok && u != nil
}

type AuthConfig struct {
	GoogleClientID string
	DevAuthBypass  bool
	SecureCookies  bool
}

type AuthHandler struct {
	store *store.PostgresStore
	cfg   AuthConfig
}

func NewAuthHandler(st *store.PostgresStore, cfg AuthConfig) *AuthHandler {
	return &AuthHandler{store: st, cfg: cfg}
}

func (a *AuthHandler) extractToken(r *http.Request) string {
	if authz := r.Header.Get("Authorization"); strings.HasPrefix(authz, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
	}
	if c, err := r.Cookie(sessionCookieName); err == nil {
		return strings.TrimSpace(c.Value)
	}
	return ""
}

// RequireAuth resolves the authenticated user from Bearer token / HttpOnly cookie,
// falling back to a local dev user when DevAuthBypass is enabled.
func (a *AuthHandler) RequireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if token := a.extractToken(r); token != "" {
			if user, err := a.store.GetUserBySessionToken(r.Context(), token); err == nil {
				ctx := context.WithValue(r.Context(), userCtxKey, user)
				next(w, r.WithContext(ctx))
				return
			}
		}

		if a.cfg.DevAuthBypass {
			devUser, err := a.store.EnsureDevUser(r.Context())
			if err != nil {
				writeJSONError(w, http.StatusInternalServerError, "failed to initialize dev user")
				return
			}
			ctx := context.WithValue(r.Context(), userCtxKey, devUser)
			next(w, r.WithContext(ctx))
			return
		}

		writeJSONError(w, http.StatusUnauthorized, "authentication required")
	}
}

// HandleGoogleLogin verifies a Google Identity Services ID token and issues a session.
func (a *AuthHandler) HandleGoogleLogin(w http.ResponseWriter, r *http.Request) {
	if a.cfg.GoogleClientID == "" {
		writeJSONError(w, http.StatusServiceUnavailable, "google sign-in is not configured on this server")
		return
	}

	var req struct {
		IDToken string `json:"idToken"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.IDToken) == "" {
		writeJSONError(w, http.StatusBadRequest, "missing idToken")
		return
	}

	payload, err := idtoken.Validate(r.Context(), req.IDToken, a.cfg.GoogleClientID)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "invalid google id token")
		return
	}

	email, _ := payload.Claims["email"].(string)
	name, _ := payload.Claims["name"].(string)
	picture, _ := payload.Claims["picture"].(string)

	user, err := a.store.UpsertGoogleUser(r.Context(), payload.Subject, email, name, picture)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to persist user account")
		return
	}

	sessionToken, err := a.store.CreateSession(r.Context(), user.ID, sessionTTL)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to create session")
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    sessionToken,
		Path:     "/",
		HttpOnly: true,
		Secure:   a.cfg.SecureCookies,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(sessionTTL.Seconds()),
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"user":  user,
		"token": sessionToken,
	})
}

func (a *AuthHandler) HandleMe(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "not authenticated")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user":          user,
		"devAuthBypass": a.cfg.DevAuthBypass,
	})
}

func (a *AuthHandler) HandleLogout(w http.ResponseWriter, r *http.Request) {
	if token := a.extractToken(r); token != "" {
		_ = a.store.DeleteSession(r.Context(), token)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"loggedOut": true})
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func mapStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrInvalidInput):
		writeJSONError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, store.ErrForbidden):
		writeJSONError(w, http.StatusForbidden, "you do not own this strategy")
	case errors.Is(err, store.ErrNotFound):
		writeJSONError(w, http.StatusNotFound, "strategy or version not found")
	default:
		writeJSONError(w, http.StatusInternalServerError, "internal database error")
	}
}
