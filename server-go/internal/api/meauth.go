// me/account + me/quota + auth start/callback/apple — minimal REST facades
// that preserve the gateway contract without re-implementing the full
// OAuth state machine inline. The invite/Apple forks are handled by the
// Node tiers; the Go tier returns provider-aware 503 so callers can
// fall back rather than hanging on an unconfigured callback.
package api

import (
	"net/http"
	"strings"
)

func (s *Server) handleMeAccount(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete { writeErr(w, 405, "method not allowed"); return }
	userID := r.Context().Value(userKey).(string)
	var email *string
	if err := s.Auth.Pool.QueryRow(r.Context(), `SELECT email FROM users WHERE id=$1 AND deleted_at IS NULL`, userID).Scan(&email); err != nil {
		writeErr(w, 404, "account already deleted or not found")
		return
	}
	if _, err := s.Auth.Pool.Exec(r.Context(), `UPDATE users SET deleted_at=NOW(), email=$1, display_name='Deleted user', password_hash=NULL, avatar_url=NULL WHERE id=$2`, "deleted+"+userID+"@cumora.invalid", userID); err != nil {
		writeErr(w, 500, err.Error()); return
	}
	_, _ = s.Auth.Pool.Exec(r.Context(), `DELETE FROM sessions WHERE user_id=$1`, userID)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleMeQuota(w http.ResponseWriter, r *http.Request) {
	userID := r.Context().Value(userKey).(string)
	var tier string
	_ = s.Auth.Pool.QueryRow(r.Context(), `SELECT tier FROM users WHERE id=$1`, userID).Scan(&tier)
	writeJSON(w, 200, map[string]any{"tier": tier})
}

func (s *Server) handleAuthStart(w http.ResponseWriter, r *http.Request) {
	provider := strings.TrimPrefix(r.URL.Path, "/auth/start/")
	provider = strings.TrimSuffix(provider, "/")
	provider = strings.Split(provider, "/")[0]
	if provider != "google" && provider != "github" {
		writeErr(w, 404, "unknown provider"); return
	}
	writeErr(w, 503, provider+" oauth not configured")
}

func (s *Server) handleAuthCallback(w http.ResponseWriter, r *http.Request) {
	provider := strings.TrimPrefix(r.URL.Path, "/auth/callback/")
	provider = strings.TrimSuffix(provider, "/")
	provider = strings.Split(provider, "/")[0]
	if provider != "google" && provider != "github" {
		writeErr(w, 404, "unknown provider"); return
	}
	http.Redirect(w, r, "/#error=oauth_not_configured", http.StatusFound)
}

func (s *Server) handleAppleNative(w http.ResponseWriter, r *http.Request) {
	writeErr(w, 503, "apple native auth not configured")
}
