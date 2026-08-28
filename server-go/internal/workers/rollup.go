// Package workers — background workers with context-driven graceful
// shutdown (GO_MIGRATION.md §4.12). First member: the llm_calls_rollup
// refresher, ported 1:1 from server/src/agents/llm-rollup.ts.
package workers

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ROLLUP_LOCK_KEY is distinct from the migration's SCHEMA_LOCK_KEY.
const rollupLockKey = 7_643_178_926_211

const (
	steadyWindowHours = 3       // trailing recompute window + clock-skew slack
	maxBackfillHours  = 95 * 24 // dashboard range is 90d; cap backfill
	retentionHours    = 95 * 24 // drop buckets older than this
)

// execer is satisfied by *pgxpool.Pool and *pgxpool.Conn (the tick runs
// on its lock-held connection).
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// RefreshLlmRollup upserts every hourly bucket whose source rows are
// newer than sinceHours; returns the bucket count written.
func RefreshLlmRollup(ctx context.Context, pool execer, sinceHours int) (int, error) {
	if sinceHours < 1 {
		sinceHours = 1
	}
	tag, err := pool.Exec(ctx, `
		INSERT INTO llm_calls_rollup (
		   bucket_hour, company_id, agent_id, purpose, model, source, daemon_version,
		   calls, ok_calls, failed_calls, rate_limited_calls,
		   input_tokens, cached_input_tokens, cache_creation_tokens, output_tokens, reasoning_tokens,
		   cost_usd, cost_estimated)
		 SELECT date_trunc('hour', created_at), company_id, agent_id, purpose, model, source, daemon_version,
		        COUNT(*),
		        COUNT(*) FILTER (WHERE status = 'ok'),
		        COUNT(*) FILTER (WHERE status != 'ok'),
		        COUNT(*) FILTER (WHERE status = 'rate_limited'),
		        COALESCE(SUM(input_tokens), 0),
		        COALESCE(SUM(cached_input_tokens), 0),
		        COALESCE(SUM(cache_creation_tokens), 0),
		        COALESCE(SUM(output_tokens), 0),
		        COALESCE(SUM(reasoning_tokens), 0),
		        COALESCE(SUM(cost_usd), 0),
		        BOOL_OR(cost_estimated)
		   FROM llm_calls
		  WHERE created_at >= date_trunc('hour', NOW()) - ($1::int * INTERVAL '1 hour')
		  GROUP BY 1, 2, 3, 4, 5, 6, 7
		 ON CONFLICT (bucket_hour, company_id, agent_id, purpose, model, source, daemon_version)
		 DO UPDATE SET
		   calls = EXCLUDED.calls,
		   ok_calls = EXCLUDED.ok_calls,
		   failed_calls = EXCLUDED.failed_calls,
		   rate_limited_calls = EXCLUDED.rate_limited_calls,
		   input_tokens = EXCLUDED.input_tokens,
		   cached_input_tokens = EXCLUDED.cached_input_tokens,
		   cache_creation_tokens = EXCLUDED.cache_creation_tokens,
		   output_tokens = EXCLUDED.output_tokens,
		   reasoning_tokens = EXCLUDED.reasoning_tokens,
		   cost_usd = EXCLUDED.cost_usd,
		   cost_estimated = EXCLUDED.cost_estimated`,
		sinceHours)
	if err != nil {
		return 0, fmt.Errorf("rollup refresh: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// RunLlmRollupTick is one refresh pass: advisory-lock single-writer,
// gap-fill window (full backfill on an empty table), upsert, prune.
// Best-effort — failures retry next tick.
func RunLlmRollupTick(ctx context.Context, pool *pgxpool.Pool) (skipped bool, buckets int, sinceHours int, err error) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return false, 0, 0, err
	}
	defer conn.Release()

	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, rollupLockKey).Scan(&locked); err != nil {
		return false, 0, 0, err
	}
	if !locked {
		return true, 0, 0, nil // another replica owns this tick
	}
	defer conn.Exec(ctx, `SELECT pg_advisory_unlock($1)`, rollupLockKey)

	// Window = max(steady, gap since newest bucket), capped at backfill
	// reach; NULL max (empty table) → full backfill.
	var gap *int
	if err := conn.QueryRow(ctx,
		`SELECT CEIL(EXTRACT(EPOCH FROM (NOW() - MAX(bucket_hour))) / 3600.0)::int
		   FROM llm_calls_rollup`).Scan(&gap); err != nil {
		return false, 0, 0, err
	}
	if gap == nil {
		sinceHours = maxBackfillHours
	} else {
		sinceHours = *gap + 1
		if sinceHours < steadyWindowHours {
			sinceHours = steadyWindowHours
		}
		if sinceHours > maxBackfillHours {
			sinceHours = maxBackfillHours
		}
	}

	buckets, err = RefreshLlmRollup(ctx, conn, sinceHours)
	if err != nil {
		return false, 0, 0, err
	}
	// Retention prune.
	if _, err := conn.Exec(ctx,
		`DELETE FROM llm_calls_rollup WHERE bucket_hour < NOW() - ($1::int * INTERVAL '1 hour')`,
		retentionHours); err != nil {
		return false, 0, 0, fmt.Errorf("rollup retention: %w", err)
	}
	return false, buckets, sinceHours, nil
}

// StartLlmRollupRefresher runs the first tick immediately, then on the
// interval, until ctx is cancelled. interval <= 0 disables.
func StartLlmRollupRefresher(ctx context.Context, pool *pgxpool.Pool, interval time.Duration) {
	if interval <= 0 {
		log.Println("[llm-rollup] disabled (interval <= 0)")
		return
	}
	tick := func() {
		t0 := time.Now()
		skipped, buckets, since, err := RunLlmRollupTick(ctx, pool)
		if err != nil {
			log.Printf("[llm-rollup] tick failed: %v", err)
			return
		}
		if !skipped {
			log.Printf("[llm-rollup] refreshed %d buckets (window=%dh) in %s", buckets, since, time.Since(t0).Round(time.Millisecond))
		}
	}
	tick() // backfill immediately after boot
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			tick()
		}
	}
}
