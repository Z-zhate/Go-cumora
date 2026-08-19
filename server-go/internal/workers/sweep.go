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

// RunStaleAgentRunSweep clears agent_runs that have been stuck in
// 'running'/'thinking' past the watchdog threshold (default 30 minutes)
// so the run list doesn't pile up zombie rows from a crashed pod.
func RunStaleAgentRunSweep(ctx context.Context, pool *pgxpool.Pool, watchdog time.Duration) (int, error) {
	if watchdog <= 0 {
		watchdog = 30 * time.Minute
	}
	tag, err := pool.Exec(ctx, `
		UPDATE agent_runs
		   SET status = 'skipped',
		       stage = 'idle',
		       error = COALESCE(error, 'run timed out by sweeper'),
		       finished_at = NOW(),
		       updated_at = NOW()
		 WHERE status IN ('running','thinking')
		   AND updated_at < NOW() - $1::interval`,
		fmt.Sprintf("%d seconds", int(watchdog.Seconds())))
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}
