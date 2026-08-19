// Authentication-adjacent REST endpoints: logout, auth/me, preferences,
// and one-time ws-ticket issuance. Session/ticket tokens are stored only
// as SHA-256 base64url hashes.
package api

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	auth := r.Header.Get("Authorization")
	if strings.HasPrefix(auth, "Bearer ") {
		token := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		if token != "" {
			_, _ = s.Auth.Pool.Exec(r.Context(), `DELETE FROM sessions WHERE token_hash = $1`, HashToken(token))
		}
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	userID := r.Context().Value(userKey).(string)
	var out struct {
		ID, Email, DisplayName string
		EmailVerifiedAt        *time.Time `json:"emailVerifiedAt"`
		IsAdmin                bool       `json:"isAdmin"`
	}
	if err := s.Auth.Pool.QueryRow(r.Context(), `SELECT id,email,display_name,email_verified_at,is_admin FROM users WHERE id=$1`, userID).Scan(&out.ID, &out.Email, &out.DisplayName, &out.EmailVerifiedAt, &out.IsAdmin); err != nil {
		writeErr(w, 404, "user not found")
		return
	}
	writeJSON(w, 200, map[string]any{"id": out.ID, "email": out.Email, "displayName": out.DisplayName, "emailVerifiedAt": out.EmailVerifiedAt, "isAdmin": out.IsAdmin})
}

func (s *Server) handlePreferences(w http.ResponseWriter, r *http.Request) {
	userID := r.Context().Value(userKey).(string)
	switch r.Method {
	case http.MethodGet:
		var prefs json.RawMessage
		if err := s.Auth.Pool.QueryRow(r.Context(), `SELECT prefs FROM user_preferences WHERE user_id=$1`, userID).Scan(&prefs); err != nil {
			writeJSON(w, 200, map[string]any{})
			return
		}
		if len(prefs) == 0 {
			prefs = []byte(`{}`)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(prefs)
	case http.MethodPut:
		var raw json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil || len(raw) == 0 {
			writeErr(w, 400, "invalid preferences")
			return
		}
		var v any
		if json.Unmarshal(raw, &v) != nil {
			writeErr(w, 400, "invalid preferences")
			return
		}
		if _, err := s.Auth.Pool.Exec(r.Context(), `INSERT INTO user_preferences(user_id,prefs,updated_at) VALUES($1,$2::jsonb,NOW()) ON CONFLICT(user_id) DO UPDATE SET prefs=EXCLUDED.prefs,updated_at=NOW()`, userID, string(raw)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	default:
		writeErr(w, 405, "method not allowed")
	}
}

func (s *Server) handleWSTicket(w http.ResponseWriter, r *http.Request) {
	userID := r.Context().Value(userKey).(string)
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	ticket := hex.EncodeToString(b[:])
	expires := time.Now().Add(60 * time.Second)
	if _, err := s.Auth.Pool.Exec(r.Context(), `INSERT INTO ws_tickets(token_hash,user_id,expires_at) VALUES($1,$2,$3)`, HashToken(ticket), userID, expires); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ticket": ticket, "expiresAt": expires.Format(time.RFC3339)})
}
