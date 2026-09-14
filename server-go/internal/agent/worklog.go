// Worklog — tenant-scoped anti-duplicate-work claims (inproc-client.ts
// claimWork/releaseWork parity). Agents claim a (taskType, subject)
// before creating docs / calendar events / search artifacts; the first
// claim wins via HSETNX, others are told WHO holds it and how long ago.
// Claims auto-expire (5 min) so stalls don't deadlock the tenant.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/infra"
)

// WorklogEntry mirrors the Node WorklogEntry shape.
type WorklogEntry struct {
	AgentID   string `json:"agentId"`
	TaskType  string `json:"taskType"`
	Subject   string `json:"subject"`
	StartedAt int64  `json:"startedAt"` // unix ms
}

// WorklogKey = cgpool:worklog:<scopeKey> (scopeKey: tenant:<companyId>
// or convo:<conversationId>).
func WorklogKey(scopeKey string) string {
	return "cgpool:worklog:" + scopeKey
}

// NormalizeWorkSubject makes trivially-different phrasings collide:
// lowercase, whitespace-flattened, trimmed, 80-char cap.
func NormalizeWorkSubject(subject string) string {
	s := strings.TrimSpace(strings.Join(strings.Fields(strings.ToLower(subject)), " "))
	if len(s) > 80 {
		s = s[:80]
	}
	return s
}

// WorklogField = <taskType>::<normalized subject>.
func WorklogField(taskType, subject string) string {
	return taskType + "::" + NormalizeWorkSubject(subject)
}

// ClaimWorkResult is the outcome of a claim attempt.
type ClaimWorkResult struct {
	Accepted bool
	Existing *WorklogEntry
}

// ClaimWork takes a tenant-scoped worklog claim. Fail-open: a Redis
// outage grants the claim (worst case: duplicate work once — the
// status quo without the worklog).
func ClaimWork(ctx context.Context, r *infra.Redis, scopeKey, agentID, taskType, subject string, ttl time.Duration) (ClaimWorkResult, error) {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	key := WorklogKey(scopeKey)
	field := WorklogField(taskType, subject)
	now := time.Now().UnixMilli()
	entry := WorklogEntry{AgentID: agentID, TaskType: taskType, Subject: subject, StartedAt: now}

	tryWrite := func() (bool, error) {
		written, err := r.HSetNX(ctx, key, field, mustJSON(entry))
		if err != nil {
			return false, err
		}
		if written {
			_ = r.Expire(ctx, key, ttl)
			return true, nil
		}
		return false, nil
	}

	written, err := tryWrite()
	if err != nil {
		// Fail-open on Redis errors.
		log.Printf("[worklog] claimWork(%s) failed — fail-open: %v", agentID, err)
		return ClaimWorkResult{Accepted: true}, nil
	}
	if written {
		return ClaimWorkResult{Accepted: true}, nil
	}

	// Someone else holds it (or a stale entry past TTL).
	raw, err := r.HGet(ctx, key, field)
	if err != nil {
		// Race: released between HSETNX and HGET — retry once.
		if retry, err2 := tryWrite(); err2 == nil && retry {
			return ClaimWorkResult{Accepted: true}, nil
		}
		return ClaimWorkResult{Accepted: false, Existing: &WorklogEntry{
			AgentID: "<unknown>", TaskType: taskType, Subject: subject, StartedAt: now,
		}}, nil
	}
	existing, ok := parseEntry(raw)
	if !ok {
		_ = r.HDel(ctx, key, field) // corrupt value — drop it
		return ClaimWorkResult{Accepted: false, Existing: &WorklogEntry{
			AgentID: "<unknown>", TaskType: taskType, Subject: subject, StartedAt: now,
		}}, nil
	}
	if now-existing.StartedAt > ttl.Milliseconds() {
		// Stale claim — evict and take it over.
		_ = r.HDel(ctx, key, field)
		if retake, err2 := tryWrite(); err2 == nil && retake {
			return ClaimWorkResult{Accepted: true}, nil
		}
		if refreshedRaw, err3 := r.HGet(ctx, key, field); err3 == nil {
			if refreshed, ok := parseEntry(refreshedRaw); ok {
				return ClaimWorkResult{Accepted: false, Existing: &refreshed}, nil
			}
		}
		return ClaimWorkResult{Accepted: false, Existing: &existing}, nil
	}
	return ClaimWorkResult{Accepted: false, Existing: &existing}, nil
}

// ReleaseWork removes the claim only when the caller is the holder.
func ReleaseWork(ctx context.Context, r *infra.Redis, scopeKey, agentID, taskType, subject string) {
	key := WorklogKey(scopeKey)
	field := WorklogField(taskType, subject)
	raw, err := r.HGet(ctx, key, field)
	if err != nil {
		return
	}
	if existing, ok := parseEntry(raw); ok && existing.AgentID == agentID {
		_ = r.HDel(ctx, key, field)
	}
}

func parseEntry(raw string) (WorklogEntry, bool) {
	var e WorklogEntry
	if err := json.Unmarshal([]byte(raw), &e); err != nil {
		return e, false
	}
	return e, true
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("{%q:%q}", "agentId", "marshal-failed")
	}
	return string(b)
}
