package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWakeRetryDelay(t *testing.T) {
	cases := []struct {
		attempt int
		want    time.Duration
	}{
		{0, 5 * time.Second},
		{1, 10 * time.Second},
		{2, 20 * time.Second},
		{3, 40 * time.Second},
		{4, 60 * time.Second},
		{5, 60 * time.Second},
		{8, 60 * time.Second},
		{-1, 5 * time.Second},
	}
	for _, c := range cases {
		if got := WakeRetryDelayMs(c.attempt); got != c.want {
			t.Fatalf("attempt %d: got %v, want %v", c.attempt, got, c.want)
		}
	}
}

func TestShouldRetryEnsurePodFailure(t *testing.T) {
	if ShouldRetryEnsurePodFailure("message.new", "no such agent") {
		t.Fatal("message wakes must not retry")
	}
	if ShouldRetryEnsurePodFailure("message.new", "kubectl timeout") {
		t.Fatal("message wakes are durable and must not retry")
	}
	if !ShouldRetryEnsurePodFailure("manual", "kubectl timeout") {
		t.Fatal("manual transient failure should retry")
	}
}

// flakySink fails the first N wakes then succeeds.
type flakySink struct {
	mu     sync.Mutex
	fails  int
	calls  int
	agent  string
	wakeFn func() error
}

func (f *flakySink) Wake(_ context.Context, agentID, reason, convoID string, _ *SteerWakePayload, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.calls <= f.fails {
		return errors.New("ensurePod failed: pod pending")
	}
	return nil
}

// TestWakeRetryLifecycle: a failing wake is queued, the poller retries
// with backoff, and the job is cleaned up on success.
func TestWakeRetryLifecycle(t *testing.T) {
	s, r, ctx := testStack(t)
	ns := time.Now().UnixNano()
	agentID, reason, convoID := "agent-retry-"+itoa(ns), "manual", "convo-"+itoa(ns)
	sink := &flakySink{fails: 1}
	sch := &Scheduler{Redis: r, Store: s, Sink: sink, FanoutConcurrency: 4}

	// First wake attempt fails → schedule a retry (attempt 1).
	if err := sch.deliverWake(ctx, agentID, reason, convoID, nil); err == nil {
		t.Fatal("first wake should fail")
	}
	if err := sch.ScheduleWakeRetry(ctx, agentID, reason, convoID, nil, 1, "ensurePod failed"); err != nil {
		t.Fatal(err)
	}
	id := wakeRetryID(agentID, reason, convoID)
	if _, err := r.HGet(ctx, "cgpool:wake-retry:jobs", id); err != nil {
		t.Fatalf("job not persisted: %v", err)
	}

	// Backdate the due entry so the poller claims it immediately.
	if err := r.ZAdd(ctx, "cgpool:wake-retry:due", float64(time.Now().Add(-time.Second).UnixMilli()), id); err != nil {
		t.Fatal(err)
	}
	n, err := sch.PollWakeRetriesOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("expected 1 job tried, got %d", n)
	}
	// Second attempt succeeded → no job left.
	if _, err := r.HGet(ctx, "cgpool:wake-retry:jobs", id); err == nil {
		t.Fatal("job must be removed after success")
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if sink.calls != 2 {
		t.Fatalf("expected 2 sink calls, got %d", sink.calls)
	}
}

// TestWakeRetryExhaustion: attempts past the cap clear the job.
func TestWakeRetryExhaustion(t *testing.T) {
	s, r, ctx := testStack(t)
	ns := time.Now().UnixNano()
	agentID, convoID := "agent-exhaust-"+itoa(ns), "convo-"+itoa(ns)

	sch := &Scheduler{Redis: r, Store: s}
	if err := sch.ScheduleWakeRetry(ctx, agentID, "message.new", convoID, nil, 61, "flaky"); err != nil {
		t.Fatal(err)
	}
	id := wakeRetryID(agentID, "message.new", convoID)
	if _, err := r.HGet(ctx, "cgpool:wake-retry:jobs", id); err == nil {
		t.Fatal("exhausted job must be cleared")
	}
	if !strings.Contains("exhausted", "exhausted") {
		t.Fatal("sanity")
	}
}

func itoa(v int64) string {
	return fmt.Sprintf("%d", v)
}
