package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

func hashInvitationToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (s *Server) handlePublicInvitation(w http.ResponseWriter, r *http.Request) {
	token := strings.Trim(strings.TrimPrefix(r.URL.Path, "/invitations/"), "/")
	parts := strings.Split(token, "/")
	if len(parts) > 2 || token == "" {
		writeErr(w, 400, "bad token")
		return
	}
	if len(parts) == 2 && parts[1] == "accept" {
		s.handleInvitationAccept(w, r, parts[0])
		return
	}
	if r.Method != http.MethodGet || len(parts) != 1 || len(parts[0]) < 8 {
		writeErr(w, 400, "bad token")
		return
	}
	s.handleInvitationPreview(w, r, parts[0])
}

func (s *Server) handleInvitationPreview(w http.ResponseWriter, r *http.Request, token string) {
	var viewerID, viewerEmail string
	if raw := bearerOrHeader(r); raw != "" {
		if id, err := s.Auth.ResolveSession(r.Context(), raw); err == nil {
			viewerID = id
			_ = s.Auth.Pool.QueryRow(r.Context(), `SELECT email FROM users WHERE id = $1`, id).Scan(&viewerEmail)
		}
	}
	var (
		companyID, companyName, companySlug, role string
		inviterName                               *string
		email, note                               *string
		maxUses, useCount                         int
		createdAt, expiresAt                      time.Time
		revokedAt                                 *time.Time
	)
	err := s.Auth.Pool.QueryRow(r.Context(), `
		SELECT i.company_id, c.name, c.slug, u.display_name,
		       i.email, i.role, i.note, i.max_uses, i.use_count,
		       i.created_at, i.expires_at, i.revoked_at
		  FROM company_invitations i
		  JOIN companies c ON c.id = i.company_id
		  LEFT JOIN users u ON u.id = i.invited_by
		 WHERE i.token_hash = $1`, hashInvitationToken(token)).Scan(
		&companyID, &companyName, &companySlug, &inviterName, &email, &role, &note,
		&maxUses, &useCount, &createdAt, &expiresAt, &revokedAt)
	if err != nil {
		if err == pgx.ErrNoRows {
			writeJSON(w, 200, map[string]any{"status": "not_found"})
			return
		}
		writeErr(w, 500, err.Error())
		return
	}
	status := "valid"
	if revokedAt != nil {
		status = "revoked"
	} else if time.Now().After(expiresAt) {
		status = "expired"
	} else if useCount >= maxUses {
		status = "consumed"
	} else if viewerID != "" {
		var one int
		if err := s.Auth.Pool.QueryRow(r.Context(),
			`SELECT 1 FROM company_members WHERE company_id = $1 AND user_id = $2 LIMIT 1`, companyID, viewerID).Scan(&one); err == nil {
			status = "already_member"
		} else if email != nil && strings.TrimSpace(*email) != "" && !strings.EqualFold(strings.TrimSpace(*email), strings.TrimSpace(viewerEmail)) {
			status = "wrong_email"
		}
	} else if email != nil && strings.TrimSpace(*email) != "" && viewerEmail != "" && !strings.EqualFold(strings.TrimSpace(*email), strings.TrimSpace(viewerEmail)) {
		status = "wrong_email"
	}
	writeJSON(w, 200, map[string]any{
		"status": status,
		"invitation": map[string]any{
			"role":        role,
			"email":       email,
			"note":        note,
			"expiresAt":   expiresAt.UTC().Format(time.RFC3339Nano),
			"createdAt":   createdAt.UTC().Format(time.RFC3339Nano),
			"inviterName": inviterName,
			"company":     map[string]any{"id": companyID, "name": companyName, "slug": companySlug},
			"multiUse":    maxUses > 1,
		},
	})
}

func (s *Server) handleInvitationAccept(w http.ResponseWriter, r *http.Request, token string) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	raw := bearerOrHeader(r)
	if raw == "" {
		writeErr(w, 401, "unauthorized")
		return
	}
	userID, err := s.Auth.ResolveSession(r.Context(), raw)
	if err != nil {
		writeErr(w, 401, "unauthorized")
		return
	}
	if blocked, msg := freeCompanyGate(r.Context(), s.Auth.Pool, userID); blocked {
		writeErr(w, 403, msg)
		return
	}
	ctx := r.Context()
	var (
		email, displayName string
		avatarURL          *string
	)
	if err := s.Auth.Pool.QueryRow(ctx,
		`SELECT email, display_name, avatar_url FROM users WHERE id = $1`, userID).Scan(&email, &displayName, &avatarURL); err != nil {
		writeErr(w, 401, "session points to missing user")
		return
	}
	hash := hashInvitationToken(token)
	tx, err := s.Auth.Pool.Begin(ctx)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer tx.Rollback(ctx)
	var (
		companyID, role, invitedBy string
		invitedEmail               *string
		maxUses, useCount          int
		expiresAt                  time.Time
		revokedAt                  *time.Time
	)
	err = tx.QueryRow(ctx, `
		SELECT company_id, email, role, invited_by, max_uses, use_count, expires_at, revoked_at
		  FROM company_invitations
		 WHERE token_hash = $1 FOR UPDATE`, hash).Scan(
		&companyID, &invitedEmail, &role, &invitedBy, &maxUses, &useCount, &expiresAt, &revokedAt)
	if err != nil {
		if err == pgx.ErrNoRows {
			writeErr(w, 404, "invitation not found")
			return
		}
		writeErr(w, 500, err.Error())
		return
	}
	if revokedAt != nil {
		writeErr(w, 410, "invitation revoked")
		return
	}
	if time.Now().After(expiresAt) {
		writeErr(w, 410, "invitation expired")
		return
	}
	if useCount >= maxUses {
		writeErr(w, 410, "invitation already used")
		return
	}
	if invitedEmail != nil && strings.TrimSpace(*invitedEmail) != "" && !strings.EqualFold(strings.TrimSpace(*invitedEmail), strings.TrimSpace(email)) {
		writeErr(w, 403, "this invitation is reserved for another email")
		return
	}
	var existingRole string
	err = tx.QueryRow(ctx, `SELECT role FROM company_members WHERE company_id = $1 AND user_id = $2`, companyID, userID).Scan(&existingRole)
	if err == nil {
		if err := tx.Rollback(ctx); err != nil && err != pgx.ErrTxClosed {
			writeErr(w, 500, err.Error())
			return
		}
		writeCompanyMembership(w, ctx, s, companyID, userID, existingRole, true)
		return
	}
	if err != pgx.ErrNoRows {
		writeErr(w, 500, err.Error())
		return
	}
	if displayName == "" {
		displayName = userID
	}
	initial := strings.ToUpper(string([]rune(displayName)[0]))
	if _, err := tx.Exec(ctx, `
		INSERT INTO company_members (company_id, user_id, role)
		VALUES ($1, $2, $3)
		ON CONFLICT (company_id, user_id) DO NOTHING`, companyID, userID, role); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO participants (id, kind, name, role, initial, avatar_bg, avatar_url, status, company_id)
		VALUES ($1, 'human', $2, NULL, $3, '#FF8870', $4, 'avail', $5)
		ON CONFLICT (id, company_id) DO NOTHING`, userID, displayName, initial, avatarURL, companyID); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if _, err := tx.Exec(ctx, `
		UPDATE company_invitations
		   SET use_count = use_count + 1, last_accepted_at = NOW(), last_accepted_by = $2
		 WHERE token_hash = $1`, hash, userID); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	_ = invitedBy
	writeCompanyMembership(w, ctx, s, companyID, userID, role, false)
}

func writeCompanyMembership(w http.ResponseWriter, ctx context.Context, s *Server, companyID, userID, role string, already bool) {
	var name, slug string
	if err := s.Auth.Pool.QueryRow(ctx, `SELECT name, slug FROM companies WHERE id = $1`, companyID).Scan(&name, &slug); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":            true,
		"alreadyMember": already,
		"company":       map[string]any{"id": companyID, "name": name, "slug": slug, "role": role},
	})
}
