// Turn fingerprint idempotency (turn.ts parity): if a wake fires but
// the agent's inbox is unchanged (same message ids), the LLM call is
// skipped — nothing changed since the last completed turn. Only
// successful runs advance the fingerprint; failed turns stay retryable.
// Synthetic wakes (idle/background/poll) embed a timestamp so they
// never dedupe.
package agent

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// Fingerprints maps agentID → fingerprint of the inbox it last completed
// against (process-local, like the Node lastCompletedInbox).
type Fingerprints struct {
	mu   sync.Mutex
	last map[string]string
}

// NewFingerprints builds the store.
func NewFingerprints() *Fingerprints {
	return &Fingerprints{last: make(map[string]string)}
}

// Completed returns the agent's last-completed fingerprint ("" when none).
func (f *Fingerprints) Completed(agentID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last[agentID]
}

// MarkCompleted records a successful turn's fingerprint.
func (f *Fingerprints) MarkCompleted(agentID, fingerprint string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.last[agentID] = fingerprint
}

// IsDuplicate reports whether the wake's inbox is unchanged since the
// agent's last completed turn.
func (f *Fingerprints) IsDuplicate(agentID, fingerprint string) bool {
	return fingerprint != "" && f.Completed(agentID) == fingerprint
}

// FingerprintForInbox = the joined message ids of the inbox.
func FingerprintForInbox(ids []string) string {
	return strings.Join(ids, ",")
}

// FingerprintIdle — idle wakes always carry a fresh timestamp.
func FingerprintIdle(now time.Time) string {
	return "idle:" + now.UTC().Format(time.RFC3339Nano)
}

// FingerprintBackgroundScan — same, keyed on the source.
func FingerprintBackgroundScan(source string, now time.Time) string {
	if source == "" {
		source = "scanner"
	}
	return fmt.Sprintf("background_scan:%s:%s", source, now.UTC().Format(time.RFC3339Nano))
}

// FingerprintPoll — keyed on message/phase/votes plus a timestamp.
func FingerprintPoll(messageID, phase string, totalVotes int, now time.Time) string {
	return fmt.Sprintf("poll:%s:%s:%d:%s", messageID, phase, totalVotes, now.UTC().Format(time.RFC3339Nano))
}
