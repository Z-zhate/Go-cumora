package workers

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// insertRun seeds one agent_runs row with an explicit status/age and
// registers its removal. `updatedAge` drives the stale-run watchdog AND the
// boot reconciliation's heartbeat test; `startedAge` only feeds the columns
// neither function reads.
func insertRun(t *testing.T, ctx context.Context, companyID, status string, startedAge, updatedAge time.Duration) string {
	t.Helper()
	pool := testPool(t)
	id := fmt.Sprintf("run-t-%d-%s", time.Now().UnixNano(), status)
	if _, err := pool.Exec(ctx, `
		INSERT INTO agent_runs (id, agent_id, company_id, status, started_at, updated_at)
		VALUES ($1, 'agent-reconcile-test', $2, $3, NOW() - $4::interval, NOW() - $5::interval)`,
		id, companyID, status,
		fmt.Sprintf("%d seconds", int(startedAge.Seconds())),
		fmt.Sprintf("%d seconds", int(updatedAge.Seconds()))); err != nil {
		t.Fatalf("seed run %s: %v", status, err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM agent_runs WHERE id = $1`, id)
	})
	return id
}

func runStatus(t *testing.T, ctx context.Context, id string) (status string, errText *string, finished bool) {
	t.Helper()
	pool := testPool(t)
	if err := pool.QueryRow(ctx,
		`SELECT status, error, finished_at IS NOT NULL FROM agent_runs WHERE id = $1`, id).
		Scan(&status, &errText, &finished); err != nil {
		t.Fatalf("read run %s: %v", id, err)
	}
	return status, errText, finished
}

// TestReconcileInFlightRunsClosesOrphans is the regression guard for the
// zombie-run bug: a server restart takes the pods with it, so in-flight
// turns never call /runtime/runs/:id/finish and would otherwise sit in
// 'running' until the much slower watchdog notices.
func TestReconcileInFlightRunsClosesOrphans(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	company := fmt.Sprintf("c-reconcile-%d", time.Now().UnixNano())

	// Silent orphans: no events and no heartbeat for well past the grace. The
	// 18-minute watchdog would NOT have reaped these yet, so the boot
	// reconciliation is the only thing that closes them promptly.
	running := insertRun(t, ctx, company, "running", 20*time.Minute, 20*time.Minute)
	thinking := insertRun(t, ctx, company, "thinking", 20*time.Minute, 20*time.Minute)
	// A terminal row and another company's row must be left alone.
	completed := insertRun(t, ctx, company, "completed", 20*time.Minute, 20*time.Minute)
	other := insertRun(t, ctx, "c-other-"+company, "running", 20*time.Minute, 20*time.Minute)

	// The remote default DB in testPool may not be reachable from CI; the
	// scoped call keeps this assertion independent of leftover rows.
	n, err := ReconcileInFlightRuns(ctx, pool, company, DefaultReconcileGrace)
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if n < 2 {
		t.Fatalf("reconciled %d rows, want >= 2 (this company's in-flight runs)", n)
	}

	for _, tc := range []struct {
		id   string
		want string
	}{
		{running, "failed"},
		{thinking, "failed"},
		{completed, "completed"},
	} {
		got, errText, finished := runStatus(t, ctx, tc.id)
		if got != tc.want {
			t.Fatalf("run %s status = %q, want %q", tc.id, got, tc.want)
		}
		if tc.want == "failed" {
			if !finished {
				t.Fatalf("run %s: finished_at not stamped", tc.id)
			}
			if errText == nil || *errText == "" {
				t.Fatalf("run %s: error not set (needs an operator-visible reason)", tc.id)
			}
		}
	}

	// The other company's in-flight run survives: reconciliation is scoped.
	if got, _, _ := runStatus(t, ctx, other); got != "running" {
		t.Fatalf("other company's run = %q, want untouched %q", got, "running")
	}
}

// TestReconcileInFlightRunsAllCompanies covers the "" (unscoped) call the
// boot path uses when no company filter is configured.
//
// NOTE: this call is global by design (a server serves every company), so it
// runs with the REAL grace window — never a toy one. A short grace here would
// reap healthy runs in a shared dev database mid-hop; the seeded row is
// minutes stale precisely so the window is what decides, not luck.
func TestReconcileInFlightRunsAllCompanies(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	company := fmt.Sprintf("c-reconcile-all-%d", time.Now().UnixNano())
	id := insertRun(t, ctx, company, "running", 20*time.Minute, 20*time.Minute)

	if _, err := ReconcileInFlightRuns(ctx, pool, "", DefaultReconcileGrace); err != nil {
		t.Fatalf("reconcile all: %v", err)
	}
	if got, _, _ := runStatus(t, ctx, id); got != "failed" {
		t.Fatalf("run = %q, want failed after unscoped reconcile", got)
	}
}

// TestStaleAgentRunSweepHonoursThreshold pins the watchdog boundary: rows
// past the threshold are reaped, rows inside it are not. The 18-minute
// default is the contract (declared in main.go's boot wiring).
func TestStaleAgentRunSweepHonoursThreshold(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	company := fmt.Sprintf("c-watchdog-%d", time.Now().UnixNano())

	stale := insertRun(t, ctx, company, "running", 20*time.Minute, 20*time.Minute)
	fresh := insertRun(t, ctx, company, "running", 2*time.Minute, 2*time.Minute)

	// Drive the tick directly so the test does not wait on a ticker.
	if _, err := RunStaleAgentRunSweep(ctx, pool, 18*time.Minute); err != nil {
		t.Fatalf("sweep: %v", err)
	}

	if got, errText, finished := runStatus(t, ctx, stale); got != "skipped" {
		t.Fatalf("stale run = %q, want skipped", got)
	} else if !finished || errText == nil || *errText == "" {
		t.Fatalf("stale run: finished_at/error not stamped (got finished=%v)", finished)
	}
	if got, _, _ := runStatus(t, ctx, fresh); got != "running" {
		t.Fatalf("fresh run = %q, want untouched running (watchdog is too aggressive)", got)
	}
}

// TestReconcileInFlightRunsLeavesLiveRunsAlone is the guard for the outage the
// grace window exists to prevent: the pods do not die when a server process
// does, so a second server booting against the same database must NOT close the
// other instance's live runs. A run is live while it still shows either
// liveness signal — fresh agent_events, or a fresh run heartbeat.
func TestReconcileInFlightRunsLeavesLiveRunsAlone(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	company := fmt.Sprintf("c-reconcile-live-%d", time.Now().UnixNano())

	// Old heartbeat but the pod is still emitting events (the cloud-pod shape:
	// codex turns never touch updated_at).
	eventsLive := insertRun(t, ctx, company, "running", 20*time.Minute, 20*time.Minute)
	if _, err := pool.Exec(ctx, `
		INSERT INTO agent_events (id, run_id, agent_id, company_id, kind, title, created_at)
		VALUES ($1, $2, 'agent-reconcile-test', $3, 'status.heartbeat', 'Agent is still thinking', NOW())`,
		"e-"+eventsLive, eventsLive, company); err != nil {
		t.Fatal(err)
	}

	// Fresh heartbeat, no events (engines that ping /runs/:id/heartbeat even
	// while quiet inside a long model hop).
	heartbeatLive := insertRun(t, ctx, company, "running", 20*time.Minute, 0)

	n, err := ReconcileInFlightRuns(ctx, pool, company, 3*time.Minute)
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if n != 0 {
		t.Fatalf("reconciled %d rows, want 0 (both runs are still alive)", n)
	}
	for _, id := range []string{eventsLive, heartbeatLive} {
		if got, errText, _ := runStatus(t, ctx, id); got != "running" {
			t.Fatalf("live run %s = %q (err=%v), want untouched running", id, got, errText)
		}
	}
}

// TestReconcileInFlightRunsClosesSilentRun pins the other side of the same
// boundary: once BOTH signals go quiet past the grace window, the row is an
// orphan and must be closed.
func TestReconcileInFlightRunsClosesSilentRun(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	company := fmt.Sprintf("c-reconcile-silent-%d", time.Now().UnixNano())
	id := insertRun(t, ctx, company, "running", 20*time.Minute, 20*time.Minute)
	// A stale event must not count as life either.
	if _, err := pool.Exec(ctx, `
		INSERT INTO agent_events (id, run_id, agent_id, company_id, kind, title, created_at)
		VALUES ($1, $2, 'agent-reconcile-test', $3, 'status.heartbeat', 'stale', NOW() - INTERVAL '20 minutes')`,
		"e-"+id, id, company); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM agent_events WHERE run_id=$1`, id) })

	if _, err := ReconcileInFlightRuns(ctx, pool, company, 3*time.Minute); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if got, errText, finished := runStatus(t, ctx, id); got != "failed" || !finished || errText == nil {
		t.Fatalf("silent run = %q finished=%v err=%v, want failed+stamped+reason", got, finished, errText)
	}
}
