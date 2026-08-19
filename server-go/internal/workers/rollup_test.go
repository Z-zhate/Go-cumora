package workers

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("MIGRATE_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://root:root@192.168.10.241:5432/cumora_poc?sslmode=disable"
	}
	if !strings.HasPrefix(dsn, "postgres://") && !strings.HasPrefix(dsn, "postgresql://") {
		t.Fatalf("refusing non-postgres URL shape: %q", dsn)
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("pgxpool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// seedLlmCalls inserts rows across two hourly buckets with distinct
// statuses and usage, under a unique company id.
func seedLlmCalls(t *testing.T, pool *pgxpool.Pool, ctx context.Context) (companyID string) {
	t.Helper()
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID = "c-" + ns

	rows := []struct {
		id, purpose, model, source, status string
		in, out, reas                      int
		cost                               float64
		hoursAgo                            int
	}{
		{"a", "agent-turn", "m1", "cloud", "ok", 10, 5, 2, 0.01, 0},
		{"b", "agent-turn", "m1", "cloud", "ok", 20, 8, 3, 0.02, 0},
		{"c", "agent-turn", "m1", "cloud", "failed", 5, 0, 0, 0.0, 0},
		{"d", "agent-turn", "m1", "local", "rate_limited", 2, 0, 0, 0.0, 0},
		{"e", "agent-turn", "m2", "cloud", "ok", 30, 9, 1, 0.03, 2}, // older bucket
	}
	for _, r := range rows {
		_, err := pool.Exec(ctx, `
			INSERT INTO llm_calls (id, company_id, agent_id, purpose, source, model, status,
				input_tokens, output_tokens, reasoning_tokens, cost_usd, cost_estimated, created_at)
			VALUES ($1,$2,'agent-test',$3,$4,$5,$6,$7,$8,$9,$10,TRUE, NOW() - ($11::int * INTERVAL '1 hour'))`,
			"llm-"+ns+"-"+r.id, companyID, r.purpose, r.source, r.model, r.status,
			r.in, r.out, r.reas, r.cost, r.hoursAgo)
		if err != nil {
			t.Fatalf("seed llm_calls: %v", err)
		}
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM llm_calls WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM llm_calls_rollup WHERE company_id=$1`, companyID)
	})
	return companyID
}

// TestRollupRefresh: buckets are aggregated with correct status/token
// counts, idempotent on re-run, and gated by the advisory lock.
func TestRollupRefresh(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	companyID := seedLlmCalls(t, pool, ctx)

	// First pass: window covers both buckets (gap-fill on empty table).
	// NOTE: llm_calls may contain rows from other test runs (the rollup
	// is a global scan), so the bucket COUNT is not asserted globally —
	// the per-company rows below are the scoped contract.
	skipped, _, since, err := RunLlmRollupTick(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if skipped {
		t.Fatal("first tick must not be skipped")
	}
	// The window is either a full backfill (empty table) or the steady
	// window (residual rows from other runs) — both are valid; only the
	// floor matters.
	if since < steadyWindowHours {
		t.Fatalf("window = %dh, want >= steady %dh", since, steadyWindowHours)
	}

	// Row-level assertions keyed by (model, source).
	type row struct {
		calls, ok, failed, rl int64
		in, out, reas         int64
	}
	got := map[string]row{}
	rows, err := pool.Query(ctx, `
		SELECT model || '/' || source, calls, ok_calls, failed_calls, rate_limited_calls,
		       input_tokens, output_tokens, reasoning_tokens
		  FROM llm_calls_rollup WHERE company_id=$1`, companyID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var r row
		if err := rows.Scan(&key, &r.calls, &r.ok, &r.failed, &r.rl, &r.in, &r.out, &r.reas); err != nil {
			t.Fatal(err)
		}
		got[key] = r
	}
	m1c := got["m1/cloud"]
	if m1c.calls != 3 || m1c.ok != 2 || m1c.failed != 1 || m1c.rl != 0 {
		t.Fatalf("m1/cloud bucket wrong: %+v (rate_limited is a separate local row)", m1c)
	}
	if m1c.in != 35 || m1c.out != 13 || m1c.reas != 5 {
		t.Fatalf("m1/cloud tokens wrong: %+v", m1c)
	}
	if m1l := got["m1/local"]; m1l.calls != 1 || m1l.failed != 1 || m1l.rl != 1 {
		t.Fatalf("m1/local bucket wrong: %+v", m1l)
	}
	if m2 := got["m2/cloud"]; m2.calls != 1 || m2.in != 30 {
		t.Fatalf("m2/cloud bucket wrong: %+v", m2)
	}

	// Idempotency: second pass rewrites the same buckets, no duplicates
	// for THIS company's rows.
	skipped, _, _, err = RunLlmRollupTick(ctx, pool)
	if err != nil || skipped {
		t.Fatalf("second tick: skipped=%v err=%v", skipped, err)
	}
	var total int
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM llm_calls_rollup WHERE company_id=$1`, companyID).Scan(&total)
	if total != 3 {
		t.Fatalf("idempotency broken: %d rollup rows, want 3", total)
	}
}

// TestRollupAdvisoryLock: while a lock is held, a concurrent tick skips.
func TestRollupAdvisoryLock(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, rollupLockKey); err != nil {
		t.Fatal(err)
	}
	defer conn.Exec(ctx, `SELECT pg_advisory_unlock($1)`, rollupLockKey)

	skipped, _, _, err := RunLlmRollupTick(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if !skipped {
		t.Fatal("tick under held advisory lock must skip (single-writer)")
	}
}
