package agent

import (
	"testing"
	"time"
)

func TestFingerprintForInbox(t *testing.T) {
	a := FingerprintForInbox([]string{"m1", "m2", "m3"})
	b := FingerprintForInbox([]string{"m1", "m2", "m3"})
	if a != b {
		t.Fatalf("same inbox must fingerprint identically: %q vs %q", a, b)
	}
	if a != "m1,m2,m3" {
		t.Fatalf("join shape: %q", a)
	}
	if FingerprintForInbox([]string{"m1", "m2"}) == a {
		t.Fatal("different inbox must differ")
	}
}

func TestFingerprintSyntheticNeverDedupes(t *testing.T) {
	now := time.Now()
	if FingerprintIdle(now) == FingerprintIdle(now.Add(time.Second)) {
		t.Fatal("idle fingerprints must carry the timestamp")
	}
	if FingerprintBackgroundScan("s", now) == FingerprintBackgroundScan("s", now.Add(time.Second)) {
		t.Fatal("background fingerprints must carry the timestamp")
	}
	if FingerprintPoll("m1", "open", 3, now) == FingerprintPoll("m1", "open", 3, now.Add(time.Second)) {
		t.Fatal("poll fingerprints must carry the timestamp")
	}
}

func TestFingerprintStoreLifecycle(t *testing.T) {
	f := NewFingerprints()
	agentID := "agent-fp"
	fp := FingerprintForInbox([]string{"m1", "m2"})

	if f.IsDuplicate(agentID, fp) {
		t.Fatal("no completed turn → must not dedupe")
	}
	f.MarkCompleted(agentID, fp)
	if !f.IsDuplicate(agentID, fp) {
		t.Fatal("same inbox after completion → must skip")
	}
	// Inbox changed → new turn proceeds.
	if f.IsDuplicate(agentID, FingerprintForInbox([]string{"m1", "m2", "m3"})) {
		t.Fatal("changed inbox must not dedupe")
	}
	// A failed turn never marks: retryable.
	if f.Completed("agent-failed") != "" {
		t.Fatal("failed turns must not advance the fingerprint")
	}
	// Empty fingerprint never dedupes (safety).
	if f.IsDuplicate(agentID, "") {
		t.Fatal("empty fingerprint must never dedupe")
	}
}
