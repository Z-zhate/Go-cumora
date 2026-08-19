// Free-tier structural limits (__integration__/free-tier-limits.test.ts
// parity): free users cap at 3 companies; free workspaces cap at 10
// active agents and 5 human members. The gates return 403 with the
// Node error text so the frontend behaves identically.
package api

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// freeTierCompanyLimit / agentLimit / humanMemberLimit mirror the Node
// constants.
const (
	freeTierCompanyLimit  = 3
	freeTierAgentLimit    = 10
	freeTierHumanLimit    = 5
)

// userTier returns the user's tier ("free" default).
func userTier(ctx context.Context, pool *pgxpool.Pool, userID string) string {
	var tier string
	if err := pool.QueryRow(ctx, `SELECT COALESCE(tier,'free') FROM users WHERE id=$1`, userID).Scan(&tier); err != nil {
		return "free"
	}
	if tier == "" {
		return "free"
	}
	return tier
}

// companyCountForUser returns how many companies the user belongs to.
func companyCountForUser(ctx context.Context, pool *pgxpool.Pool, userID string) (int, error) {
	var n int
	err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM company_members WHERE user_id=$1`, userID).Scan(&n)
	return n, err
}

// freeCompanyGate blocks free users past the company cap. Returns
// (blocked=true, errorText) when the limit is hit.
func freeCompanyGate(ctx context.Context, pool *pgxpool.Pool, userID string) (bool, string) {
	if userTier(ctx, pool, userID) != "free" {
		return false, ""
	}
	n, err := companyCountForUser(ctx, pool, userID)
	if err != nil {
		return false, ""
	}
	if n >= freeTierCompanyLimit {
		return true, fmt.Sprintf("free tier allows at most %d companies", freeTierCompanyLimit)
	}
	return false, ""
}

// freeAgentGate blocks free workspaces past the active-agent cap.
func freeAgentGate(ctx context.Context, pool *pgxpool.Pool, companyID string) (bool, string) {
	var ownerID string
	if err := pool.QueryRow(ctx, `SELECT owner_user_id FROM companies WHERE id=$1`, companyID).Scan(&ownerID); err != nil {
		return false, ""
	}
	if userTier(ctx, pool, ownerID) != "free" {
		return false, ""
	}
	var n int
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM participants
		 WHERE company_id=$1 AND kind='agent' AND departed_at IS NULL`, companyID).Scan(&n); err != nil {
		return false, ""
	}
	if n >= freeTierAgentLimit {
		return true, fmt.Sprintf("free tier allows at most %d active agents", freeTierAgentLimit)
	}
	return false, ""
}

// freeHumanGate blocks free workspaces past the human-member cap.
func freeHumanGate(ctx context.Context, pool *pgxpool.Pool, companyID string) (bool, string) {
	var ownerID string
	if err := pool.QueryRow(ctx, `SELECT owner_user_id FROM companies WHERE id=$1`, companyID).Scan(&ownerID); err != nil {
		return false, ""
	}
	if userTier(ctx, pool, ownerID) != "free" {
		return false, ""
	}
	var n int
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM participants
		 WHERE company_id=$1 AND kind='human' AND departed_at IS NULL`, companyID).Scan(&n); err != nil {
		return false, ""
	}
	if n >= freeTierHumanLimit {
		return true, fmt.Sprintf("free tier allows at most %d human members", freeTierHumanLimit)
	}
	return false, ""
}
