package api

import (
	"context"
	"strings"
	"testing"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

// TestShippingMaintenanceReadbackOverdueAndAgentSignals covers the two
// durable housekeeping actions ported from
// server/src/shipping-maintenance.ts: expired production readbacks
// (overdue + friction) and repeated agent completion/protocol
// failures (friction signal). Verifies the advisory-lock select-once
// across consecutive calls and the upsert/occurrence_count semantics.
func TestShippingMaintenanceReadbackOverdueAndAgentSignals(t *testing.T) {
	pool, _, ctx := testStack(t)
	_, companyID, _, _ := seedRestFixture(t, pool, ctx)

	builderID := "mb-builder-" + companyID
	if _, err := pool.Exec(ctx,
		`INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		 VALUES ($1,$2,'agent','B','B','#0af','resting')`,
		builderID, companyID); err != nil {
		t.Fatal(err)
	}
	runID := "ar-mb-" + companyID
	if _, err := pool.Exec(ctx, `
		INSERT INTO agent_runs (id, agent_id, company_id, status, stage, started_at, updated_at)
		 VALUES ($1,$2,$3,'completed','idle',NOW(),NOW())`,
		runID, builderID, companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM agent_runs WHERE id=$1`, runID)
		_, _ = pool.Exec(ctx, `DELETE FROM shipping_friction_reports WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM shipping_events WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM agent_events WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM shipping_releases WHERE feature_id IN (SELECT id FROM shipping_features WHERE company_id=$1)`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM shipping_features WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM participants WHERE id=$1 AND company_id=$2`, builderID, companyID)
	})

	featureID := "sf-" + companyID
	if _, err := pool.Exec(ctx, `
		INSERT INTO shipping_features (id,company_id,title,problem,desired_outcome,contract_summary,builder_ids,status,created_by,updated_by)
		 VALUES ($1,$2,'Checkout rel','p','d','c',$3::jsonb,'watching','mb-maint','mb-maint')`,
		featureID, companyID, `["`+builderID+`"]`); err != nil {
		t.Fatal(err)
	}
	releaseID := "rl-" + companyID
	if _, err := pool.Exec(ctx, `
		INSERT INTO shipping_releases (id,feature_id,environment,version,status,readback_status,readback_due_at,completed_at,smoke_evidence,created_at,updated_at)
		 VALUES ($1,$2,'production','v1','succeeded','pending',NOW()-INTERVAL '1 hour',NOW() - INTERVAL '90 minutes','[{"note":"smoke"}]'::jsonb,NOW()-INTERVAL '90 minutes',NOW()-INTERVAL '90 minutes')`,
		releaseID, featureID); err != nil {
		t.Fatal(err)
	}

	// 3 protocol violations in the last 24h — must promote.
	for i := 0; i < 3; i++ {
		if _, err := pool.Exec(ctx, `
			INSERT INTO agent_events (id,run_id,company_id,agent_id,kind,title,data,created_at)
			 VALUES ($1,$2,$3,$4,'turn.protocol_violation','protocol breach','{}'::jsonb,NOW()-INTERVAL '2 hours')`,
			"ae-"+companyID+"-p-"+string(rune('a'+i)), runID, companyID, builderID); err != nil {
			t.Fatal(err)
		}
	}
	// A single completion_rejected must NOT promote (count < 3).
	if _, err := pool.Exec(ctx, `
		INSERT INTO agent_events (id,run_id,company_id,agent_id,kind,title,data,created_at)
		 VALUES ($1,$2,$3,$4,'turn.completion_rejected','completion rejected','{}'::jsonb,NOW()-INTERVAL '1 hour')`,
		"ae-"+companyID+"-c1", runID, companyID, builderID); err != nil {
		t.Fatal(err)
	}

	srv := &Server{Auth: &Store{Pool: pool}, Agent: &agent.Store{Pool: pool}}
	overdue, signals, err := srv.RunShippingMaintenance(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if overdue != 1 {
		t.Fatalf("overdue = %d, want 1", overdue)
	}
	if signals != 1 {
		t.Fatalf("signals = %d, want 1 (protocol_violation × 3)", signals)
	}

	var rbStatus string
	if err := pool.QueryRow(ctx, `SELECT readback_status FROM shipping_releases WHERE id=$1`, releaseID).Scan(&rbStatus); err != nil {
		t.Fatal(err)
	}
	if rbStatus != "overdue" {
		t.Fatalf("readback_status = %q, want overdue", rbStatus)
	}

	var frCount int
	if err := pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM shipping_friction_reports WHERE company_id=$1 AND source_key=$2`,
		companyID, "release-readback:"+releaseID).Scan(&frCount); err != nil {
		t.Fatal(err)
	}
	if frCount != 1 {
		t.Fatalf("friction rows for readback = %d, want 1", frCount)
	}

	var evCount int
	if err := pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM shipping_events WHERE company_id=$1 AND kind='release.readback_overdue'`,
		companyID).Scan(&evCount); err != nil {
		t.Fatal(err)
	}
	if evCount != 1 {
		t.Fatalf("overdue events = %d, want 1", evCount)
	}

	var sigTitle string
	if err := pool.QueryRow(ctx,
		`SELECT title FROM shipping_friction_reports WHERE company_id=$1 AND source='agent-observability'`,
		companyID).Scan(&sigTitle); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sigTitle, "protocol") {
		t.Fatalf("signal title = %q, want protocol", sigTitle)
	}

	// A second run: overdue is a no-op (already 'overdue'). The agent
	// signal still matches (source data isn't consumed) — it's a
	// re-promote that upserts on (company_id, source_key), so the
	// friction row count must stay at 1.
	overdue2, signals2, err := srv.RunShippingMaintenance(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if overdue2 != 0 {
		t.Fatalf("second tick overdue=%d, want 0", overdue2)
	}
	if signals2 != 1 {
		t.Fatalf("second tick signals=%d, want 1 (re-promote)", signals2)
	}
	var sigRows int
	if err := pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM shipping_friction_reports WHERE company_id=$1 AND source='agent-observability'`,
		companyID).Scan(&sigRows); err != nil {
		t.Fatal(err)
	}
	if sigRows != 1 {
		t.Fatalf("agent-observability friction rows = %d, want 1 (upsert)", sigRows)
	}
}

// TestShippingMaintenanceAdvisoryLockSingleWinner: only one body runs
// across concurrent calls; the others observe (0, 0) and return. This
// is the multi-replica safety contract that lets start* workers run on
// every replica without double-emitting overdue reports.
func TestShippingMaintenanceAdvisoryLockSingleWinner(t *testing.T) {
	pool, _, ctx := testStack(t)
	_, companyID, _, _ := seedRestFixture(t, pool, ctx)

	builderID := "al-builder-" + companyID
	if _, err := pool.Exec(ctx,
		`INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		 VALUES ($1,$2,'agent','B','B','#0af','resting')`,
		builderID, companyID); err != nil {
		t.Fatal(err)
	}
	featureID := "sfa-" + companyID
	releaseID := "rla-" + companyID
	if _, err := pool.Exec(ctx, `
		INSERT INTO shipping_features (id,company_id,title,problem,desired_outcome,contract_summary,builder_ids,status,created_by,updated_by)
		 VALUES ($1,$2,'R','p','d','c',$3::jsonb,'watching','al','al')`,
		featureID, companyID, `["`+builderID+`"]`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO shipping_releases (id,feature_id,environment,version,status,readback_status,readback_due_at,completed_at,smoke_evidence)
		 VALUES ($1,$2,'production','v1','succeeded','pending',NOW()-INTERVAL '2 hours',NOW()-INTERVAL '2 hours','[{}]'::jsonb)`,
		releaseID, featureID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM shipping_friction_reports WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM shipping_events WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM shipping_releases WHERE feature_id IN (SELECT id FROM shipping_features WHERE company_id=$1)`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM shipping_features WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM participants WHERE id=$1 AND company_id=$2`, builderID, companyID)
	})

	srv := &Server{Auth: &Store{Pool: pool}, Agent: &agent.Store{Pool: pool}}

	const N = 4
	type result struct{ overdue, signals int }
	results := make(chan result, N)
	start := make(chan struct{})
	for i := 0; i < N; i++ {
		go func() {
			<-start
			ov, sg, err := srv.RunShippingMaintenance(context.Background())
			if err != nil {
				results <- result{-1, -1}
				return
			}
			results <- result{ov, sg}
		}()
	}
	close(start)

	var totalOverdue int
	for i := 0; i < N; i++ {
		r := <-results
		if r.overdue < 0 {
			t.Fatalf("worker error: %+v", r)
		}
		totalOverdue += r.overdue
	}
	if totalOverdue != 1 {
		t.Fatalf("total overdue across %d concurrent ticks = %d, want 1", N, totalOverdue)
	}
}
