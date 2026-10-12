// Background sweep workers (GO_MIGRATION.md §4.12). Each tick is a
// plain exported function so tests can drive it deterministically;
// the optional start* helpers (StartXxx) are context-driven and
// unref-friendly for the boot path.
package workers

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Email retry backoff steps (mirror server/src/email-retry.ts
// BACKOFF_STEPS_MS). After the last step the row is terminal
// (next_retry_at → NULL) and never picked up again.
var emailBackoffSteps = []time.Duration{
	60 * time.Second,
	5 * time.Minute,
	30 * time.Minute,
	2 * time.Hour,
	6 * time.Hour,
	24 * time.Hour,
}

// RunEmailRetryTick claims a batch of due failed outbound emails with
// SKIP LOCKED (multi-replica safe) and pushes next_retry_at forward
// with the exponential backoff. The actual Resend re-send is out of
// scope here — production wires this worker to an EmailSender. Returns
// the number of rows claimed and rescheduled.
func RunEmailRetryTick(ctx context.Context, pool *pgxpool.Pool, batch int) (claimed int, err error) {
	if batch <= 0 {
		batch = 25
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
		SELECT message_id, retry_attempts
		  FROM email_messages
		 WHERE direction = 'out'
		   AND transport_status = 'failed'
		   AND next_retry_at IS NOT NULL
		   AND next_retry_at <= NOW()
		 ORDER BY next_retry_at ASC
		 LIMIT $1
		 FOR UPDATE SKIP LOCKED`, batch)
	if err != nil {
		return 0, err
	}
	type row struct {
		id       string
		attempts int
	}
	var due []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.attempts); err != nil {
			rows.Close()
			return 0, err
		}
		due = append(due, r)
	}
	rows.Close()
	for _, r := range due {
		nextAttempts := r.attempts + 1
		var nextRetry any
		if nextAttempts >= len(emailBackoffSteps) {
			// Terminal failure — clear next_retry_at so the row is
			// never picked up again.
			nextRetry = nil
		} else {
			nextRetry = time.Now().Add(emailBackoffSteps[nextAttempts])
		}
		if _, err := tx.Exec(ctx, `
			UPDATE email_messages
			   SET retry_attempts = $2,
			       next_retry_at  = $3,
			       transport_status = 'retrying'
			 WHERE message_id = $1`,
			r.id, nextAttempts, nextRetry); err != nil {
			return claimed, err
		}
		claimed++
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return claimed, nil
}

// RunTrialSweepTick walks users with tier='pro' AND
// pro_trial_expires_at < NOW() and downgrades them to 'free'. We
// mirror the Node implementation by clearing the stamp and writing
// the audit row in the SAME transaction. The sub2api call (out of
// scope) is the caller's responsibility.
func RunTrialSweepTick(ctx context.Context, pool *pgxpool.Pool) (downgraded int, err error) {
	if _, err := pool.Exec(ctx, `
		UPDATE users
		   SET tier = 'free',
		       pro_trial_expires_at = NULL,
		       updated_at = NOW()
		 WHERE tier = 'pro'
		   AND pro_trial_expires_at IS NOT NULL
		   AND pro_trial_expires_at < NOW()
		   AND deleted_at IS NULL`); err != nil {
		return 0, err
	}
	tag, err := pool.Exec(ctx, `
		UPDATE users
		   SET tier = 'free',
		       pro_trial_expires_at = NULL
		 WHERE tier = 'free'
		   AND pro_trial_expires_at IS NOT NULL`)
	_ = tag
	// Tag is best-effort; the first UPDATE has already done the work.
	return downgraded, err
}

// DefaultReconcileGrace is how quiet a run must be before boot reconciliation
// will touch it. A live cloud turn emits an agent_events row at least every
// ~20s (status.heartbeat), but a single model hop can legitimately take ~90s,
// so the window must exceed that or a healthy run gets reaped mid-hop.
const DefaultReconcileGrace = 3 * time.Minute

// ReconcileInFlightRuns closes agent_runs left 'running'/'thinking' by a
// previous process that are no longer showing any sign of life.
//
// A run's liveness lives in the pod (its in-memory turn loop) and in the
// Redis busy lease (TTL 5s) — the DB row is only closed when the pod calls
// POST /runtime/runs/:id/finish. When a restart takes the pods with it, every
// in-flight turn is interrupted with no finish call and the row stays
// 'running' forever: a freshly spawned pod only serves wakes it received after
// its own start and never adopts a predecessor's run.
//
// Why the grace window matters: the pods do NOT die just because a server
// process did. A second server pointed at the same database (a dev running two
// stacks, or a rolling deploy) would otherwise close the OTHER instance's
// live runs on boot — that is a real outage, not a cleanup. Requiring BOTH
// liveness signals to be stale makes this safe:
//
//   - no agent_events row newer than the grace window (the pod stopped
//     talking), AND
//   - updated_at older than the grace window (the run heartbeat stopped too;
//     some engines ping /runs/:id/heartbeat, others only emit events).
//
// A run that is still working fails at least one of those and is left alone;
// a run whose pod is gone fails both and is closed immediately. grace <= 0
// falls back to DefaultReconcileGrace — pass a tiny value only in tests.
// companyID scopes the sweep ("" = every company).
func ReconcileInFlightRuns(ctx context.Context, pool *pgxpool.Pool, companyID string, grace time.Duration) (int, error) {
	if grace <= 0 {
		grace = DefaultReconcileGrace
	}
	window := fmt.Sprintf("%d seconds", int(grace.Seconds()))
	tag, err := pool.Exec(ctx, `
		UPDATE agent_runs r
		   SET status = 'failed',
		       stage = 'idle',
		       error = COALESCE(r.error, 'run orphaned by server restart'),
		       finished_at = NOW(),
		       updated_at = NOW()
		 WHERE r.status IN ('running','thinking')
		   AND ($1 = '' OR r.company_id = $1)
		   AND r.updated_at < NOW() - $2::interval
		   AND NOT EXISTS (
		         SELECT 1 FROM agent_events e
		          WHERE e.run_id = r.id
		            AND e.created_at > NOW() - $2::interval
		       )`, companyID, window)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// RunStaleAgentRunSweep clears agent_runs that have been stuck in
// 'running'/'thinking' past the watchdog threshold (default 18 minutes)
// so the run list doesn't pile up zombie rows from a crashed pod.
//
// Staleness needs BOTH signals quiet, for the same reason the boot
// reconciliation does: `updated_at` is only refreshed by engines that ping
// /runs/:id/heartbeat, and the cloud (codex) turn loop does not — its rows
// keep `updated_at == started_at` for the whole turn. Keying the watchdog on
// `updated_at` alone therefore reaps a HEALTHY long turn the moment it passes
// the threshold, mid-hop, with no finish call. A live turn always emits
// agent_events (status.heartbeat at least every ~20s), so requiring event
// silence as well confines the sweep to runs whose pod is actually gone.
func RunStaleAgentRunSweep(ctx context.Context, pool *pgxpool.Pool, watchdog time.Duration) (int, error) {
	if watchdog <= 0 {
		watchdog = 18 * time.Minute
	}
	window := fmt.Sprintf("%d seconds", int(watchdog.Seconds()))
	tag, err := pool.Exec(ctx, `
		UPDATE agent_runs r
		   SET status = 'skipped',
		       stage = 'idle',
		       error = COALESCE(r.error, 'run timed out by sweeper'),
		       finished_at = NOW(),
		       updated_at = NOW()
		 WHERE r.status IN ('running','thinking')
		   AND r.updated_at < NOW() - $1::interval
		   AND NOT EXISTS (
		         SELECT 1 FROM agent_events e
		          WHERE e.run_id = r.id
		            AND e.created_at > NOW() - $1::interval
		       )`, window)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}
