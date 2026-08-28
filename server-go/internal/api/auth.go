// Package api — the phase-3 REST surface. First member: the auth
// middleware chain (auth.ts + router.ts parity): session-token
// resolution (sha256-base64url hash, expiry/idle/suspension checks),
// tenant resolution via x-company-id, and role gates.
package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// SessionIdleTTL mirrors Node auth.ts's 14-day idle window. The
// hard expiry remains the 30-day database expires_at value minted by
// OAuth; either limit invalidates a session.
const SessionIdleTTL = 14 * 24 * time.Hour

// ErrUnauthorized is the 401 outcome.
var ErrUnauthorized = errors.New("unauthorized")

// HashToken mirrors auth.ts hashToken: sha256 + base64url.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// Store is the auth DB surface.
type Store struct {
	Pool *pgxpool.Pool
}

// ResolveSession validates a session token and returns the user id
// (auth.ts resolveSession parity: expiry + idle + suspended/deleted).
func (s *Store) ResolveSession(ctx context.Context, token string) (string, error) {
	tokenHash := HashToken(token)
	var userID string
	var expiresAt, lastUsedAt time.Time
	var suspendedAt, deletedAt *time.Time
	err := s.Pool.QueryRow(ctx, `
		SELECT s.user_id, s.expires_at, s.last_used_at, u.suspended_at, u.deleted_at
		  FROM sessions s
		  JOIN users u ON u.id = s.user_id
		 WHERE s.token_hash = $1`, tokenHash).
		Scan(&userID, &expiresAt, &lastUsedAt, &suspendedAt, &deletedAt)
	if err != nil {
		return "", ErrUnauthorized
	}
	now := time.Now()
	if expiresAt.Before(now) {
		return "", ErrUnauthorized
	}
	if lastUsedAt.Before(now.Add(-SessionIdleTTL)) {
		return "", ErrUnauthorized
	}
	if suspendedAt != nil || deletedAt != nil {
		return "", ErrUnauthorized
	}
	// Best-effort last_used bump (fire-and-forget; failures don't
	// invalidate the session).
	_, _ = s.Pool.Exec(ctx,
		`UPDATE sessions SET last_used_at = NOW() WHERE token_hash = $1`, tokenHash)
	return userID, nil
}

// UserRow is the /me surface.
type UserRow struct {
	ID    string  `json:"id"`
	Email string  `json:"email"`
	Name  *string `json:"name"`
}

// GetUser returns the user's identity.
func (s *Store) GetUser(ctx context.Context, userID string) (*UserRow, error) {
	var u UserRow
	err := s.Pool.QueryRow(ctx,
		`SELECT id, email, display_name FROM users WHERE id = $1`, userID).Scan(&u.ID, &u.Email, &u.Name)
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// ResolveCompany validates the caller's membership of the requested
// tenant (router.ts requireCompany parity): 403 when not a member.
func (s *Store) ResolveCompany(ctx context.Context, userID, requested string) (string, error) {
	var one int
	err := s.Pool.QueryRow(ctx,
		`SELECT 1 FROM company_members WHERE company_id = $1 AND user_id = $2 LIMIT 1`,
		requested, userID).Scan(&one)
	if err != nil {
		return "", errors.New("not a member of this company")
	}
	return requested, nil
}

// MemberRole returns the caller's role in the tenant (default member).
func (s *Store) MemberRole(ctx context.Context, companyID, userID string) (string, error) {
	var role string
	err := s.Pool.QueryRow(ctx,
		`SELECT role FROM company_members WHERE company_id = $1 AND user_id = $2 LIMIT 1`,
		companyID, userID).Scan(&role)
	if err != nil {
		return "member", nil
	}
	return role, nil
}

// PrivilegedRoles are owner/admin (router.ts PRIVILEGED_ROLES).
var privilegedRoles = map[string]bool{"owner": true, "admin": true}

// RequireRole checks the role gate (router.ts requireCompanyRole).
func RequireRole(role string, allowed map[string]bool) error {
	if !allowed[role] {
		return errors.New("this action requires an owner or admin of the workspace")
	}
	return nil
}

// RequirePrivileged is the standard gate.
func RequirePrivileged(role string) error {
	return RequireRole(role, privilegedRoles)
}
