// me/account + me/quota + auth start/callback/apple — minimal REST facades
// that preserve the gateway contract without re-implementing the full
// OAuth state machine inline. The invite/Apple forks are handled by the
// Node tiers; the Go tier returns provider-aware 503 so callers can
// fall back rather than hanging on an unconfigured callback.
package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

func (s *Server) handleMeAccount(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeErr(w, 405, "method not allowed")
		return
	}
	userID := r.Context().Value(userKey).(string)
	var email *string
	if err := s.Auth.Pool.QueryRow(r.Context(), `SELECT email FROM users WHERE id=$1 AND deleted_at IS NULL`, userID).Scan(&email); err != nil {
		writeErr(w, 404, "account already deleted or not found")
		return
	}
	if _, err := s.Auth.Pool.Exec(r.Context(), `UPDATE users SET deleted_at=NOW(), email=$1, display_name='Deleted user', password_hash=NULL, avatar_url=NULL WHERE id=$2`, "deleted+"+userID+"@cumora.invalid", userID); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	_, _ = s.Auth.Pool.Exec(r.Context(), `DELETE FROM sessions WHERE user_id=$1`, userID)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleMeQuota(w http.ResponseWriter, r *http.Request) {
	userID := r.Context().Value(userKey).(string)
	// router.ts /me/quota parity: {configured:false} without sub2api;
	// {configured:true, snapshot} when provisioned. Network glitches
	// degrade to snapshot:null + error, never a 500 (the settings tab
	// just shows "unavailable").
	if !agent.Sub2apiConfigured() {
		writeJSON(w, 200, map[string]any{"configured": false, "snapshot": nil})
		return
	}
	var subID *int64
	_ = s.Auth.Pool.QueryRow(r.Context(),
		`SELECT sub2api_user_id FROM users WHERE id=$1`, userID).Scan(&subID)
	if subID == nil {
		writeJSON(w, 200, map[string]any{"configured": true, "snapshot": nil})
		return
	}
	client := &agent.Sub2apiClient{}
	snap, err := client.GetUserQuota(r.Context(), *subID)
	if err != nil || snap == nil {
		writeJSON(w, 200, map[string]any{"configured": true, "snapshot": nil, "error": "sub2api unreachable"})
		return
	}
	writeJSON(w, 200, map[string]any{"configured": true, "snapshot": snap})
}

// userTier reads users.tier for the response extras.
func (s *Server) userTier(r *http.Request, userID string) string {
	var tier string
	_ = s.Auth.Pool.QueryRow(r.Context(), `SELECT tier FROM users WHERE id=$1`, userID).Scan(&tier)
	return tier
}

func (s *Server) handleAppleNative(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var body struct {
		IdentityToken string  `json:"identityToken"`
		Email         *string `json:"email"`
		Name          *string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.IdentityToken) == "" {
		writeErr(w, 400, "identityToken required")
		return
	}
	claims, err := VerifyAppleIdentityToken(r.Context(), body.IdentityToken, []string{"io.cumora.app"})
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	// Apple only includes email on first sign-in. Reuse the linked
	// identity's stored email for subsequent tokens.
	email := claims.Email
	if email == nil {
		email = body.Email
	}
	if email == nil {
		var stored string
		if err := s.Auth.Pool.QueryRow(r.Context(), `SELECT email_lower FROM user_identities WHERE provider='apple' AND provider_id=$1`, claims.Sub).Scan(&stored); err == nil {
			email = &stored
		}
	}
	if email == nil || strings.TrimSpace(*email) == "" {
		writeErr(w, 400, "apple sign-in: email not available")
		return
	}
	name := strings.TrimSpace(valueOr(body.Name, strings.SplitN(*email, "@", 2)[0]))
	profile := &oauthProfile{ProviderID: claims.Sub, Email: strings.ToLower(strings.TrimSpace(*email)), DisplayName: name}
	userID, err := s.findOrCreateOAuthUser(r.Context(), "apple", profile, "")
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	rawToken := newOAuthState()
	if _, err := s.Auth.Pool.Exec(r.Context(), `
		INSERT INTO sessions (token_hash,user_id,expires_at,last_used_at,ip,user_agent)
		VALUES ($1,$2,NOW()+INTERVAL '30 days',NOW(),$3,$4)`, HashToken(rawToken), userID, clientIP(r), r.UserAgent()); err != nil {
		writeErr(w, 500, "session failed")
		return
	}
	var displayName, resultEmail string
	_ = s.Auth.Pool.QueryRow(r.Context(), `SELECT display_name,email FROM users WHERE id=$1`, userID).Scan(&displayName, &resultEmail)
	var companyID *string
	_ = s.Auth.Pool.QueryRow(r.Context(), `SELECT company_id FROM company_members WHERE user_id=$1 ORDER BY joined_at LIMIT 1`, userID).Scan(&companyID)
	writeJSON(w, 200, map[string]any{"token": rawToken, "user": map[string]any{"id": userID, "email": resultEmail, "displayName": displayName}, "companyId": companyID})
}

func valueOr(v *string, fallback string) string {
	if v != nil && strings.TrimSpace(*v) != "" {
		return *v
	}
	return fallback
}
