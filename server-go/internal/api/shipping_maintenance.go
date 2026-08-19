// Package api — shipping maintenance worker.
//
// Port of server/src/shipping-maintenance.ts. Two durable housekeeping
// actions, both safe across replicas thanks to a transaction-scoped
// advisory lock:
//
//  1. Expired production readbacks → mark the release 'overdue' and
//     emit a friction report so the successful deploy does not just
//     disappear from the workspace's "what shipped last" view.
//  2. Repeated agent completion/protocol failures in the last 24h →
//     deduped friction inbox rows (a SIGNAL, not auto-product-work — a
//     human still decides whether the repeated pain deserves a feature).
//
// All work is exposed as a single Run function so tests can drive it
// deterministically without depending on the timer.
package api

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// RunShippingMaintenance runs one tick of the maintenance loop.
// It returns the number of overdue releases processed and the number
// of agent-observability friction signals promoted.
func (s *Server) RunShippingMaintenance(ctx context.Context) (overdue int, frictionSignals int, err error) {
	if s == nil || s.Auth == nil || s.Auth.Pool == nil {
		return 0, 0, fmt.Errorf("server/auth pool not configured")
	}
	return runShippingMaintenance(ctx, s.Auth.Pool)
}

func runShippingMaintenance(ctx context.Context, pool *pgxpool.Pool) (int, int, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Multi-replica safety: only the lock holder runs the body.
	var locked bool
	if err := tx.QueryRow(ctx,
		`SELECT pg_try_advisory_xact_lock(hashtext('cumora.shipping-maintenance'))`).Scan(&locked); err != nil {
		return 0, 0, err
	}
	if !locked {
		return 0, 0, nil
	}

	// 1. Promote expired pending readbacks to overdue + friction.
	rows, err := tx.Query(ctx, `
		UPDATE shipping_releases r
		   SET readback_status = 'overdue', updated_at = NOW()
		  FROM shipping_features f
		 WHERE r.feature_id = f.id
		   AND r.environment = 'production'
		   AND r.status = 'succeeded'
		   AND r.readback_status = 'pending'
		   AND r.readback_due_at < NOW()
		 RETURNING r.id, r.feature_id, f.company_id, f.title,
		           r.readback_due_at::text`)
	if err != nil {
		return 0, 0, err
	}
	type overdueRow struct {
		id, featureID, companyID, title, dueAt string
	}
	var overdueRows []overdueRow
	for rows.Next() {
		var r overdueRow
		if err := rows.Scan(&r.id, &r.featureID, &r.companyID, &r.title, &r.dueAt); err != nil {
			rows.Close()
			return 0, 0, err
		}
		overdueRows = append(overdueRows, r)
	}
	rows.Close()
	for _, r := range overdueRows {
		title := "Production readback is overdue"
		desc := fmt.Sprintf("%q shipped, but its production readback was not completed by %s.", r.title, r.dueAt)
		if _, err := tx.Exec(ctx, `
			INSERT INTO shipping_friction_reports
			  (id, company_id, feature_id, source, source_key, title, description,
			   severity, frequency, status, evidence)
			 VALUES ($1,$2,$3,'readback',$4,$5,$6,'high','once','open',$7::jsonb)
			 ON CONFLICT (company_id, source_key) WHERE source_key IS NOT NULL
			 DO UPDATE SET last_seen_at = NOW(), updated_at = NOW(), status = 'open'`,
			"fr-"+shortID()+shortID()[:4], r.companyID, r.featureID, "release-readback:"+r.id,
			title, desc,
			fmt.Sprintf(`[{"releaseId":"%s","dueAt":"%s"}]`, r.id, r.dueAt)); err != nil {
			return 0, 0, err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO shipping_events (id, company_id, feature_id, kind, data)
			 VALUES ($1,$2,$3,'release.readback_overdue',$4::jsonb)`,
			"se-"+shortID()+shortID()[:4], r.companyID, r.featureID,
			fmt.Sprintf(`{"releaseId":"%s","dueAt":"%s"}`, r.id, r.dueAt)); err != nil {
			return 0, 0, err
		}
	}

	// 2. Repeated agent completion/protocol failures → friction inbox.
	type signalRow struct {
		companyID, agentID, kind, lastSeenAt string
		occurrences                          int
	}
	sigRows, err := tx.Query(ctx, `
		SELECT company_id, agent_id, kind, count(*)::int AS occurrences,
		       max(created_at)::text AS last_seen_at
		  FROM agent_events
		 WHERE company_id IS NOT NULL
		   AND kind IN ('turn.completion_rejected', 'turn.protocol_violation')
		   AND created_at > NOW() - INTERVAL '24 hours'
		 GROUP BY company_id, agent_id, kind
		HAVING count(*) >= 3`)
	if err != nil {
		return 0, 0, err
	}
	var signals []signalRow
	for sigRows.Next() {
		var s signalRow
		if err := sigRows.Scan(&s.companyID, &s.agentID, &s.kind, &s.occurrences, &s.lastSeenAt); err != nil {
			sigRows.Close()
			return 0, 0, err
		}
		signals = append(signals, s)
	}
	sigRows.Close()
	for _, sig := range signals {
		sourceKey := fmt.Sprintf("agent-loop:%s:%s", sig.agentID, sig.kind)
		label := "Agent repeatedly declared completion without sufficient evidence"
		if sig.kind == "turn.protocol_violation" {
			label = "Agent repeatedly missed the turn completion protocol"
		}
		desc := fmt.Sprintf("@%s produced %d %s events in the last 24 hours. Review the prompt, tool ergonomics, or verification contract.",
			sig.agentID, sig.occurrences, sig.kind)
		evidence := fmt.Sprintf(`[{"agentId":"%s","eventKind":"%s","windowHours":24,"occurrences":%d}]`,
			sig.agentID, sig.kind, sig.occurrences)
		if _, err := tx.Exec(ctx, `
			INSERT INTO shipping_friction_reports
			  (id, company_id, reporter_id, source, source_key, title, description,
			   severity, frequency, status, evidence, occurrence_count, last_seen_at)
			 VALUES ($1,$2,$3,'agent-observability',$4,$5,$6,'medium','frequent','open',$7::jsonb,$8,$9::timestamptz)
			 ON CONFLICT (company_id, source_key) WHERE source_key IS NOT NULL
			 DO UPDATE SET
			   occurrence_count = GREATEST(shipping_friction_reports.occurrence_count, EXCLUDED.occurrence_count),
			   last_seen_at    = EXCLUDED.last_seen_at,
			   updated_at      = NOW(),
			   evidence        = EXCLUDED.evidence,
			   status = CASE WHEN shipping_friction_reports.status = 'dismissed' THEN 'dismissed' ELSE 'open' END`,
			"fr-"+shortID()+shortID()[:4], sig.companyID, sig.agentID, sourceKey, label, desc,
			evidence, sig.occurrences, sig.lastSeenAt); err != nil {
			return 0, 0, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, 0, err
	}
	return len(overdueRows), len(signals), nil
}

// StartShippingMaintenance runs the maintenance ticker with
// context-driven graceful shutdown (index.ts startShippingMaintenance
// parity). First tick fires immediately to catch up after boot.
func (s *Server) StartShippingMaintenance(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	tick := func() {
		overdue, signals, err := s.RunShippingMaintenance(ctx)
		if err != nil {
			fmt.Printf("[shipping] maintenance failed: %v\n", err)
			return
		}
		if overdue > 0 || signals > 0 {
			fmt.Printf("[shipping] maintenance: overdue=%d friction-signals=%d\n", overdue, signals)
		}
	}
	tick()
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
