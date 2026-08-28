// Wake-retry queue (scheduler.ts parity): ensurePod failures are
// retried with exponential backoff (5s × 2^n, capped 60s), up to
// WAKE_RETRY_MAX_ATTEMPTS. The queue lives in Redis (sorted set of due
// timestamps + a hash of job payloads) so retries survive process
// restarts and only one replica claims each due job.
package agent

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"time"
)

const (
	wakeRetryDueKey      = "cumora:wake-retry:due"
	wakeRetryJobKey      = "cumora:wake-retry:jobs"
	wakeRetryMaxAttempts = 60
	wakeRetryBatchSize   = 25
)

// WakeRetryDelayMs mirrors _wakeRetryDelayMs: 5000 * 2^min(4, attempt),
// capped at 60s. Pure + exported for tests.
func WakeRetryDelayMs(attempt int) time.Duration {
	n := attempt
	if n < 0 {
		n = 0
	}
	if n > 4 {
		n = 4
	}
	ms := 5_000 * (1 << n)
	if ms > 60_000 {
		ms = 60_000
	}
	return time.Duration(ms) * time.Millisecond
}

// ShouldRetryEnsurePodFailure mirrors _shouldRetryEnsurePodFailure:
// "no such agent" is a permanent error and is never retried.
func ShouldRetryEnsurePodFailure(reason, ensureReason string) bool {
	// Node only queues explicit manual wakes. Message-backed wakes are
	// durable in PostgreSQL and synthetic wakes are retried by their source
	// scheduler, so replaying them here can duplicate turns.
	if reason != "manual" {
		return false
	}
	return !strings.Contains(strings.ToLower(ensureReason), "no such agent")
}

// wakeRetryID = agent:reason:conversation (or '-').
func wakeRetryID(agentID, reason, convoID string) string {
	if convoID == "" {
		convoID = "-"
	}
	return agentID + ":" + reason + ":" + convoID
}

// WakeRetryJob is the persisted retry payload.
type WakeRetryJob struct {
	ID             string            `json:"id"`
	AgentID        string            `json:"agentId"`
	Reason         string            `json:"reason"`
	ConversationID string            `json:"conversationId"`
	Steer          *SteerWakePayload `json:"steerPayload,omitempty"`
	Attempt        int               `json:"attempt"`
	LastFailure    string            `json:"lastFailure"`
}

// backoff for the given attempt. Exhausted attempts clear the job.
func (s *Scheduler) ScheduleWakeRetry(ctx context.Context, agentID, reason, convoID string, steer *SteerWakePayload, attempt int, failure string) error {
	if !ShouldRetryEnsurePodFailure(reason, failure) {
		return nil
	}
	id := wakeRetryID(agentID, reason, convoID)
	if attempt > wakeRetryMaxAttempts {
		_ = s.Redis.HDel(ctx, wakeRetryJobKey, id)
		if a := DefaultAlerter(); a != nil {
			a.NotifyAlert(ctx, WakeRetryExhaustedContext(agentID, reason, convoID, failure, attempt))
		}
		log.Printf("[scheduler] wake retry exhausted for %s: %s", agentID, failure)
		return nil
	}
	job := WakeRetryJob{ID: id, AgentID: agentID, Reason: reason, ConversationID: convoID, Steer: steer, Attempt: attempt, LastFailure: failure}
	raw, err := json.Marshal(job)
	if err != nil {
		return err
	}
	if err := s.Redis.HSet(ctx, wakeRetryJobKey, id, string(raw)); err != nil {
		return err
	}
	dueAt := float64(time.Now().Add(WakeRetryDelayMs(attempt)).UnixMilli())
	return s.Redis.ZAdd(ctx, wakeRetryDueKey, dueAt, id)
}

// PollWakeRetriesOnce claims every due job and re-attempts the wake;
// failures reschedule with attempt+1. Returns the number of jobs tried.
func (s *Scheduler) PollWakeRetriesOnce(ctx context.Context) (int, error) {
	now := float64(time.Now().UnixMilli())
	ids, err := s.Redis.ZRangeByScore(ctx, wakeRetryDueKey, 0, now, wakeRetryBatchSize)
	if err != nil {
		return 0, err
	}
	tried := 0
	for _, id := range ids {
		claimed, err := s.Redis.ZRem(ctx, wakeRetryDueKey, id)
		if err != nil || claimed != 1 {
			continue // another replica claimed it
		}
		raw, err := s.Redis.HGet(ctx, wakeRetryJobKey, id)
		if err != nil {
			continue
		}
		_ = s.Redis.HDel(ctx, wakeRetryJobKey, id)
		var job WakeRetryJob
		if err := json.Unmarshal([]byte(raw), &job); err != nil {
			continue
		}
		tried++
		err = s.deliverWake(ctx, job.AgentID, job.Reason, job.ConversationID, job.Steer)
		if err != nil {
			if sErr := s.ScheduleWakeRetry(ctx, job.AgentID, job.Reason, job.ConversationID, job.Steer, job.Attempt+1, err.Error()); sErr != nil {
				log.Printf("[scheduler] reschedule %s failed: %v", id, sErr)
			}
		}
	}
	return tried, nil
}

// StartWakeRetryWorker polls on the given interval until ctx cancels.
func (s *Scheduler) StartWakeRetryWorker(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := s.PollWakeRetriesOnce(ctx); err != nil {
				log.Printf("[scheduler] wake retry worker: %v", err)
			}
		}
	}
}

// deliverWake routes one wake through the sink (wakeOne's retryable
// surface). Cloud pods go through the triage gate (injectable).
func (s *Scheduler) deliverWake(ctx context.Context, agentID, reason, convoID string, steer *SteerWakePayload) error {
	if s.Sink == nil {
		return nil
	}
	var note string
	if s.Triage != nil {
		if n, ok, err := s.Triage(ctx, agentID); err == nil {
			if !ok {
				return nil
			}
			note = n
		}
	}
	return s.Sink.Wake(ctx, agentID, reason, convoID, steer, note)
}
