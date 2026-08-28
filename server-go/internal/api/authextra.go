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
	var u struct {
		ID, Email, DisplayName string
		EmailVerifiedAt        *time.Time
		IsAdmin                bool
	}
	if err := s.Auth.Pool.QueryRow(r.Context(), `
		SELECT id,email,display_name,email_verified_at,is_admin FROM users WHERE id=$1`, userID).
		Scan(&u.ID, &u.Email, &u.DisplayName, &u.EmailVerifiedAt, &u.IsAdmin); err != nil {
		writeErr(w, 404, "user not found")
		return
	}
	type company struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Slug string `json:"slug"`
		Role string `json:"role"`
		Tier string `json:"tier"`
	}
	companies := make([]company, 0)
	rows, err := s.Auth.Pool.Query(r.Context(), `
		SELECT c.id,c.name,c.slug,cm.role,COALESCE(cu.tier,'free')
		  FROM company_members cm JOIN companies c ON c.id=cm.company_id
		  LEFT JOIN users cu ON cu.id=cm.user_id
		 WHERE cm.user_id=$1 ORDER BY cm.joined_at ASC`, userID)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var c company
			if rows.Scan(&c.ID, &c.Name, &c.Slug, &c.Role, &c.Tier) == nil {
				companies = append(companies, c)
			}
		}
	}
	providers := make([]string, 0)
	identityRows, err := s.Auth.Pool.Query(r.Context(), `SELECT provider FROM user_identities WHERE user_id=$1 ORDER BY provider`, userID)
	if err == nil {
		defer identityRows.Close()
		for identityRows.Next() {
			var provider string
			if identityRows.Scan(&provider) == nil {
				providers = append(providers, provider)
			}
		}
	}
	active := ""
	if len(companies) > 0 {
		active = companies[0].ID
	}
	writeJSON(w, 200, map[string]any{
		"user": map[string]any{
			"id": u.ID, "email": u.Email, "name": u.DisplayName,
			"emailVerified": u.EmailVerifiedAt != nil, "isAdmin": u.IsAdmin,
			"providers": providers,
		},
		"companies": companies, "activeCompanyId": active,
		"serverCapabilities": map[string]any{"invitationEmail": false},
	})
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
