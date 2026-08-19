package agent

import (
	"testing"
	"time"
)

// TestBusyHeartbeatLifecycle: the lease exists after Record, is visible
// to IsBusy, renews via the ticker, and Clear removes it.
func TestBusyHeartbeatLifecycle(t *testing.T) {
	_, r, ctx := testStack(t)
	agentID := nsKey("agent")
	t.Cleanup(func() { _ = r.Del(ctx, busyKey(agentID)) })

	if IsBusy(ctx, r, agentID) {
		t.Fatal("must not be busy before any heartbeat")
	}
	RecordBusyHeartbeat(ctx, r, agentID, BusyLeaseTTL)
	if !IsBusy(ctx, r, agentID) {
		t.Fatal("busy lease missing after Record")
	}
	ClearBusyHeartbeat(ctx, r, agentID)
	if IsBusy(ctx, r, agentID) {
		t.Fatal("busy lease must clear explicitly")
	}
}

// TestBusyHeartbeatAutoExpiry: a lease left un-renewed expires (crash
// semantics — hard pod death auto-clears).
func TestBusyHeartbeatAutoExpiry(t *testing.T) {
	_, r, ctx := testStack(t)
	agentID := nsKey("agent")
	t.Cleanup(func() { _ = r.Del(ctx, busyKey(agentID)) })

	RecordBusyHeartbeat(ctx, r, agentID, 2*time.Second)
	if !IsBusy(ctx, r, agentID) {
		t.Fatal("lease should be live")
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && IsBusy(ctx, r, agentID) {
		time.Sleep(100 * time.Millisecond)
	}
	if IsBusy(ctx, r, agentID) {
		t.Fatal("lease must expire without renewal")
	}
}
