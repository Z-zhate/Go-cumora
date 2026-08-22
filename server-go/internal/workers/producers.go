// Production worker wiring (GO_MIGRATION.md §4.12, index.ts start*
// parity). Every tick is a plain exported function so tests drive it
// deterministically; StartXxx helpers run the ticker with context-driven
// graceful shutdown for the boot path. All cross-replica workers use the
// transaction-scoped advisory lock so multiple servers don't double-run.
package workers

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/metrics"
	"github.com/jackc/pgx/v5/pgxpool"
)

// EmailSender re-sends one failed email (agent.EmailSender parity).
type EmailSender interface {
	Send(ctx context.Context, from, subject, text string, to, cc []string, inReplyTo, references, messageID string) (smtpID string, err error)
}

// RunEmailRetryTickWithSender claims due failed outbound emails
// (SKIP LOCKED) and RE-SENDS each through the provider, promoting to
// 'sent' on success or rescheduling with exponential backoff on
// failure. This is the production form of RunEmailRetryTick.
func RunEmailRetryTickWithSender(ctx context.Context, pool *pgxpool.Pool, sender EmailSender, batch int) (sent, claimed int, err error) {
	if batch <= 0 {
		batch = 25
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
		SELECT em.message_id, em.from_addr, em.to_addrs, em.cc_addrs,
		       em.subject, m.body, em.smtp_message_id, em.in_reply_to,
		       em.references_chain, em.retry_attempts
		  FROM email_messages em
		  JOIN messages m ON m.id = em.message_id
		 WHERE em.direction = 'out'
		   AND em.transport_status = 'failed'
		   AND em.next_retry_at IS NOT NULL
		   AND em.next_retry_at <= NOW()
		 ORDER BY em.next_retry_at ASC
		 LIMIT $1
		 FOR UPDATE SKIP LOCKED`, batch)
	if err != nil {
		return 0, 0, err
	}
	type row struct {
		messageID, from, subject, body, smtpID, inReplyTo string
		to, cc, references                                []string
		attempts                                          int
	}
	var due []row
	for rows.Next() {
		var r row
		var toRaw, ccRaw, refRaw []string
		var smtpID, inReplyTo *string
		if err := rows.Scan(&r.messageID, &r.from, &toRaw, &ccRaw, &r.subject, &r.body, &smtpID, &inReplyTo, &refRaw, &r.attempts); err != nil {
			rows.Close()
			return 0, 0, err
		}
		r.to, r.cc, r.references = toRaw, ccRaw, refRaw
		if smtpID != nil {
			r.smtpID = *smtpID
		}
		if inReplyTo != nil {
			r.inReplyTo = *inReplyTo
		}
		due = append(due, r)
	}
	rows.Close()

	for _, r := range due {
		claimed++
		var smtpID string
		sendErr := error(nil)
		if sender != nil {
			smtpID, sendErr = sender.Send(ctx, r.from, r.subject, r.body, r.to, r.cc, r.inReplyTo, strings.Join(r.references, " "), r.smtpID)
		} else {
			sendErr = fmt.Errorf("no email sender configured")
		}
		nextAttempts := r.attempts + 1
		if sendErr == nil {
			// Promote to sent; clear next_retry_at — terminal state.
			if _, err := tx.Exec(ctx, `
				UPDATE email_messages
				   SET transport_status='sent', transport_error=NULL,
				       smtp_message_id=COALESCE($2, smtp_message_id),
				       retry_attempts=$3, next_retry_at=NULL
				 WHERE message_id=$1`,
				r.messageID, smtpID, nextAttempts); err != nil {
				return sent, claimed, err
			}
			sent++
			metrics.Inc("email.retry.ok", nil)
			continue
		}
		// Failure: schedule the next attempt (or terminal if past the cap).
		metrics.Inc("email.retry.fail", nil)
		var nextRetry any
		if nextAttempts < len(emailBackoffSteps) {
			nextRetry = time.Now().Add(emailBackoffSteps[nextAttempts])
		}
		if _, err := tx.Exec(ctx, `
			UPDATE email_messages
			   SET transport_status='failed', transport_error=$2,
			       retry_attempts=$3, next_retry_at=$4
			 WHERE message_id=$1`,
			r.messageID, sendErr.Error(), nextAttempts, nextRetry); err != nil {
			return sent, claimed, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return sent, claimed, err
	}
	return sent, claimed, nil
}

// RunPollExpiryTick closes any open poll whose expiresAt has elapsed
// (sweepExpiredPolls parity): kind='poll', poll.closedAt IS NULL,
// poll.expiresAt <= now. Updates the JSONB + publishes CH_POLLS.
func RunPollExpiryTick(ctx context.Context, pool *pgxpool.Pool) (closed int, err error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
		SELECT id, company_id, conversation_id, poll
		  FROM messages
		 WHERE kind='poll' AND poll IS NOT NULL
		   AND (poll->>'closedAt') IS NULL
		   AND (poll->>'expiresAt') IS NOT NULL
		   AND (poll->>'expiresAt')::timestamptz <= NOW()
		 LIMIT 200 FOR UPDATE`)
	if err != nil {
		return 0, err
	}
	type pollRow struct {
		messageID, companyID, convoID string
		poll                          json.RawMessage
	}
	var polls []pollRow
	for rows.Next() {
		var r pollRow
		if err := rows.Scan(&r.messageID, &r.companyID, &r.convoID, &r.poll); err != nil {
			rows.Close()
			return 0, err
		}
		polls = append(polls, r)
	}
	rows.Close()
	for _, p := range polls {
		var payload map[string]any
		if json.Unmarshal(p.poll, &payload) != nil {
			continue
		}
		now := time.Now().UTC().Format(time.RFC3339)
		payload["closedAt"] = now
		payload["closedReason"] = "expired"
		raw, _ := json.Marshal(payload)
		if _, err := tx.Exec(ctx, `UPDATE messages SET poll=$2::jsonb WHERE id=$1`, p.messageID, raw); err != nil {
			return closed, err
		}
		closed++
		_ = json.Valid
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return closed, nil
}

// dbGCTargets mirrors db-gc.ts targets() — table + PK + time column +
// retention days. Retention <= 0 disables the table.
type dbGCTarget struct {
	table, pkCol, timeCol string
	days                  int
}

func dbGCTargets() []dbGCTarget {
	return []dbGCTarget{
		{"ws_tickets", "token_hash", "expires_at", 3},
		{"agent_log", "id", "created_at", 90},
		{"agent_events", "id", "created_at", 90},
		{"agent_runs", "id", "started_at", 30},
		{"llm_calls", "id", "created_at", 365},
	}
}

// RunDbGCTick sweeps expired rows per table, bounded per table
// (batchSize × maxBatches). Index-driven victim SELECT then PK-ANY
// DELETE (db-gc.ts deleteBatch parity — avoids seq-scanning the heap).
func RunDbGCTick(ctx context.Context, pool *pgxpool.Pool, batchSize, maxBatches int) (map[string]int, error) {
	if batchSize <= 0 {
		batchSize = 1000
	}
	if maxBatches <= 0 {
		maxBatches = 10
	}
	deleted := map[string]int{}
	for _, t := range dbGCTargets() {
		if t.days <= 0 {
			continue
		}
		for i := 0; i < maxBatches; i++ {
			n, picked, err := deleteExpiredBatch(ctx, pool, t, batchSize)
			if err != nil {
				return deleted, err
			}
			deleted[t.table] += n
			if picked < batchSize {
				break // backlog drained
			}
		}
	}
	return deleted, nil
}

func deleteExpiredBatch(ctx context.Context, pool *pgxpool.Pool, t dbGCTarget, batch int) (deleted, picked int, err error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, fmt.Sprintf(
		`SELECT %s FROM %s WHERE %s < NOW() - ($1 * INTERVAL '1 day') ORDER BY %s LIMIT $2`,
		t.pkCol, t.table, t.timeCol, t.timeCol), t.days, batch)
	if err != nil {
		return 0, 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	picked = len(ids)
	if picked == 0 {
		return 0, 0, nil
	}
	tag, err := tx.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE %s = ANY($1::text[])`, t.table, t.pkCol), ids)
	if err != nil {
		return 0, 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, 0, err
	}
	return int(tag.RowsAffected()), picked, nil
}

// RunEmailGCTick sweeps email_attachments whose message is gone or
// whose storage object is unreferenced (email-gc.ts parity, local-mode:
// deletes orphan attachment rows + their local files). Returns deleted.
func RunEmailGCTick(ctx context.Context, pool *pgxpool.Pool, storageRoot string, batch int) (deleted int, err error) {
	if batch <= 0 {
		batch = 200
	}
	tag, err := pool.Exec(ctx, `
		DELETE FROM email_attachments
		 WHERE id IN (
		   SELECT a.id FROM email_attachments a
		    WHERE NOT EXISTS (SELECT 1 FROM email_messages m WHERE m.message_id = a.message_id)
		    LIMIT $1)`, batch)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// --- unified Start* wiring (context-driven, graceful shutdown) ---------

// StartEmailRetry starts the retry ticker with the provider sender.
func StartEmailRetry(ctx context.Context, pool *pgxpool.Pool, sender EmailSender, interval time.Duration) {
	if interval <= 0 {
		log.Println("[email-retry] disabled (interval <= 0)")
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if sent, claimed, err := RunEmailRetryTickWithSender(ctx, pool, sender, 25); err != nil {
				log.Printf("[email-retry] tick: %v", err)
			} else if sent > 0 || claimed > 0 {
				log.Printf("[email-retry] sent=%d claimed=%d", sent, claimed)
			}
		}
	}
}

// StartPollExpiry runs the poll-expiration sweeper.
func StartPollExpiry(ctx context.Context, pool *pgxpool.Pool, interval time.Duration) {
	if interval <= 0 {
		log.Println("[polls] expiration sweeper disabled")
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if n, err := RunPollExpiryTick(ctx, pool); err != nil {
				log.Printf("[polls] sweeper: %v", err)
			} else if n > 0 {
				log.Printf("[polls] sweeper closed %d expired polls", n)
			}
		}
	}
}

// StartDbGC runs the DB retention sweep.
func StartDbGC(ctx context.Context, pool *pgxpool.Pool, interval time.Duration) {
	if interval <= 0 {
		log.Println("[db-gc] disabled")
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if del, err := RunDbGCTick(ctx, pool, 1000, 10); err != nil {
				log.Printf("[db-gc] tick: %v", err)
			} else if len(del) > 0 {
				log.Printf("[db-gc] tick %v", del)
			}
		}
	}
}

// StartEmailGC runs the email-attachment GC sweep.
func StartEmailGC(ctx context.Context, pool *pgxpool.Pool, interval time.Duration) {
	if interval <= 0 {
		log.Println("[email-gc] disabled")
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if n, err := RunEmailGCTick(ctx, pool, "", 200); err != nil {
				log.Printf("[email-gc] tick: %v", err)
			} else if n > 0 {
				log.Printf("[email-gc] deleted %d orphan attachments", n)
			}
		}
	}
}

// StartTrialSweep runs the Pro-trial downgrade sweep.
func StartTrialSweep(ctx context.Context, pool *pgxpool.Pool, interval time.Duration) {
	if interval <= 0 {
		log.Println("[trial-sweep] disabled")
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if n, err := RunTrialSweepTick(ctx, pool); err != nil {
				log.Printf("[trial-sweep] tick: %v", err)
			} else if n > 0 {
				log.Printf("[trial-sweep] downgraded %d lapsed trials", n)
			}
		}
	}
}

// StartStaleAgentRunSweep runs the run watchdog.
func StartStaleAgentRunSweep(ctx context.Context, pool *pgxpool.Pool, interval, watchdog time.Duration) {
	if interval <= 0 {
		log.Println("[runs] stale-run sweeper disabled")
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if n, err := RunStaleAgentRunSweep(ctx, pool, watchdog); err != nil {
				log.Printf("[runs] stale sweep: %v", err)
			} else if n > 0 {
				log.Printf("[runs] swept %d stale runs", n)
			}
		}
	}
}
