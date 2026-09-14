// Calendar dispatch scheduler (calendar.ts tickCalendar parity): every
// tick scans active events, computes the next occurrence via the
// recurrence rule, posts the agent_prompt as a 'system' message authored
// by 'calendar' into the target conversation (falling back to the
// assignee's DM with the creator), publishes message.new so the mailbox
// scheduler wakes the agent, and stamps last_fired_at. Idempotent per
// slot via the calendar_dispatches unique key.
package workers

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/cuczhangyi/go-cumora/server-go/internal/infra"
)

const (
	calendarSystemAuthorID = "calendar"
	maxCatchupMS           = int64(60 * 60 * 1000) // 1h: older slots are skipped, not fired
)

// RecurrenceRule mirrors calendar_events.recurrence JSONB.
type RecurrenceRule struct {
	Freq      string `json:"freq"` // daily | weekly | monthly | yearly
	Interval  int    `json:"interval"`
	ByWeekday []int  `json:"byweekday"` // 0=Sun..6=Sat, weekly only
	Until     string `json:"until"`
	Count     *int   `json:"count"`
}

// CalendarEventRow is one active event in the tick scan.
type CalendarEventRow struct {
	ID            string
	CompanyID     string
	CreatedBy     string
	Kind          string
	Title         string
	Description   *string
	AssigneeID    *string
	TargetConvoID *string
	AgentPrompt   *string
	StartAt       time.Time
	EndAt         *time.Time
	AllDay        bool
	Recurrence    *RecurrenceRule
	Status        string
	LastFiredAt   *time.Time
}

func addDays(t time.Time, n int) time.Time { return t.AddDate(0, 0, n) }

// stepOnce advances one recurrence interval from t.
func stepOnce(t time.Time, rule *RecurrenceRule) time.Time {
	interval := rule.Interval
	if interval < 1 {
		interval = 1
	}
	switch rule.Freq {
	case "daily":
		return addDays(t, interval)
	case "weekly":
		if len(rule.ByWeekday) == 0 {
			return addDays(t, interval*7)
		}
		// Walk forward day-by-day until we hit a permitted weekday.
		// For interval>1 skip (interval-1) full weeks first, then scan.
		candidate := addDays(t, 1)
		if interval > 1 {
			candidate = addDays(t, (interval-1)*7+1)
		}
		for i := 0; i < 14; i++ {
			dow := int(candidate.Weekday()) // Go: Sunday=0 — same as the rule encoding
			for _, allowed := range rule.ByWeekday {
				if dow == allowed {
					return candidate
				}
			}
			candidate = addDays(candidate, 1)
		}
		return candidate
	case "monthly":
		return t.AddDate(0, interval, 0)
	case "yearly":
		return t.AddDate(interval, 0, 0)
	}
	return addDays(t, interval) // unknown freq → treat as daily-ish step
}

// NextOccurrenceOnOrAfter returns the next firing time >= after, walking
// forward from start_at. Null when the series ended (no recurrence and
// already past, until exceeded, or count exhausted).
func NextOccurrenceOnOrAfter(startAt time.Time, rule *RecurrenceRule, after time.Time) *time.Time {
	if rule == nil {
		if !startAt.Before(after) {
			t := startAt
			return &t
		}
		return nil
	}
	var untilTs int64 = 1<<62 - 1
	if rule.Until != "" {
		if u, err := time.Parse(time.RFC3339, rule.Until); err == nil {
			untilTs = u.UnixMilli()
		}
	}
	maxCount := int64(1 << 30)
	if rule.Count != nil {
		maxCount = int64(*rule.Count)
	}
	current := startAt
	fired := int64(1) // start_at counts as occurrence #1
	for i := 0; i < 5000; i++ {
		if current.UnixMilli() > untilTs {
			return nil
		}
		if fired > maxCount {
			return nil
		}
		if !current.Before(after) {
			t := current
			return &t
		}
		current = stepOnce(current, rule)
		fired++
	}
	return nil
}

// renderDispatchBody emits the typed JSON payload the agent wake prompt
// can identify as a Calendar event (calendar.ts renderDispatchBody).
func renderDispatchBody(e CalendarEventRow, scheduledFor time.Time) string {
	title := e.Title
	if title == "" {
		title = "Calendar event"
	}
	m := map[string]any{
		"kind":                 "calendar_event",
		"eventId":              e.ID,
		"eventKind":            e.Kind,
		"title":                title,
		"description":          nilIfEmptyPtrStr(e.Description),
		"agentPrompt":          nilIfEmptyPtrStr(e.AgentPrompt),
		"assigneeId":           nilIfEmptyPtrStr(e.AssigneeID),
		"targetConversationId": nilIfEmptyPtrStr(e.TargetConvoID),
		"scheduledFor":         scheduledFor.UTC().Format(time.RFC3339Nano),
		"startAt":              e.StartAt.UTC().Format(time.RFC3339Nano),
		"allDay":               e.AllDay,
		"recurrence":           e.Recurrence,
		"createdBy":            e.CreatedBy,
	}
	if e.EndAt != nil {
		m["endAt"] = e.EndAt.UTC().Format(time.RFC3339Nano)
	} else {
		m["endAt"] = nil
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func nilIfEmptyPtrStr(p *string) any {
	if p == nil || *p == "" {
		return nil
	}
	return *p
}

// resolveTargetConversation picks where a dispatch lands: explicit
// target (must contain the assignee), else an existing direct convo
// between creator and assignee. Null when unsafe to post.
func resolveTargetConversation(ctx context.Context, pool *pgxpool.Pool, e CalendarEventRow) (string, error) {
	if e.TargetConvoID != nil && *e.TargetConvoID != "" {
		var members []string
		err := pool.QueryRow(ctx,
			`SELECT members FROM conversations WHERE id=$1 AND company_id=$2 LIMIT 1`,
			*e.TargetConvoID, e.CompanyID).Scan(&members)
		if err != nil {
			return "", nil // deleted / cross-tenant → skip
		}
		if e.AssigneeID != nil && *e.AssigneeID != "" {
			found := false
			for _, m := range members {
				if m == *e.AssigneeID {
					found = true
					break
				}
			}
			if !found {
				return "", nil // @mention would dangle
			}
		}
		return *e.TargetConvoID, nil
	}
	if e.AssigneeID == nil || *e.AssigneeID == "" {
		return "", nil
	}
	creatorJSON, _ := json.Marshal([]string{e.CreatedBy})
	assigneeJSON, _ := json.Marshal([]string{*e.AssigneeID})
	var id string
	err := pool.QueryRow(ctx, `
		SELECT id FROM conversations
		 WHERE company_id=$1 AND kind='direct'
		   AND members @> $2::jsonb AND members @> $3::jsonb
		 LIMIT 1`, e.CompanyID, string(creatorJSON), string(assigneeJSON)).Scan(&id)
	if err != nil {
		return "", nil // no DM exists → skip (Node does not auto-create here)
	}
	return id, nil
}

// dispatchEvent claims the (event, scheduled_for) slot idempotently,
// posts the system message, and publishes message.new.
func dispatchEvent(ctx context.Context, pool *pgxpool.Pool, redis *infra.Redis, e CalendarEventRow, scheduledFor time.Time) (fired bool, err error) {
	dispatchID := "cd-" + shortWorkerID()
	tag, err := pool.Exec(ctx, `
		INSERT INTO calendar_dispatches (id, event_id, company_id, scheduled_for, status)
		VALUES ($1,$2,$3,$4,'pending')
		ON CONFLICT (event_id, scheduled_for) DO NOTHING`,
		dispatchID, e.ID, e.CompanyID, scheduledFor)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return false, nil // another tick/replica owns this slot
	}

	// Personal events don't dispatch; the row stays for the history view.
	if e.Kind != "agent_task" || e.AssigneeID == nil || *e.AssigneeID == "" {
		reason := "no assignee"
		if e.Kind == "personal" {
			reason = "personal event"
		}
		_, _ = pool.Exec(ctx, `UPDATE calendar_dispatches SET status='skipped', error=$2 WHERE id=$1`, dispatchID, reason)
		return false, nil
	}

	conversationID, err := resolveTargetConversation(ctx, pool, e)
	if err != nil {
		return false, err
	}
	if conversationID == "" {
		_, _ = pool.Exec(ctx, `UPDATE calendar_dispatches SET status='skipped', error='no target conversation' WHERE id=$1`, dispatchID)
		return false, nil
	}

	body := renderDispatchBody(e, scheduledFor)
	var seq int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO conversation_counters (conversation_id, next_sequence)
		VALUES ($1, 2)
		ON CONFLICT (conversation_id) DO UPDATE SET next_sequence = conversation_counters.next_sequence + 1
		RETURNING next_sequence - 1`, conversationID).Scan(&seq); err != nil {
		_, _ = pool.Exec(ctx, `UPDATE calendar_dispatches SET status='failed', error=$2 WHERE id=$1`, dispatchID, err.Error())
		return false, err
	}
	messageID := "m-" + shortWorkerID()
	if _, err := pool.Exec(ctx, `
		INSERT INTO messages (id, conversation_id, author_id, kind, body, sequence, company_id)
		VALUES ($1,$2,$3,'system',$4,$5,$6)`,
		messageID, conversationID, calendarSystemAuthorID, body, seq, e.CompanyID); err != nil {
		_, _ = pool.Exec(ctx, `UPDATE calendar_dispatches SET status='failed', error=$2 WHERE id=$1`, dispatchID, err.Error())
		return false, err
	}
	if _, err := pool.Exec(ctx, `
		UPDATE calendar_dispatches SET status='dispatched', conversation_id=$2, message_id=$3 WHERE id=$1`,
		dispatchID, conversationID, messageID); err != nil {
		return false, err
	}

	if redis != nil {
		payload, _ := json.Marshal(map[string]any{
			"type": "message.new", "companyId": e.CompanyID, "conversationId": conversationID,
			"message": map[string]any{
				"id": messageID, "conversationId": conversationID,
				"authorId": calendarSystemAuthorID, "kind": "system", "body": body, "sequence": seq,
			},
		})
		_ = redis.Publish(ctx, "cgpool:msg.new", string(payload))
	}
	return true, nil
}

// RunCalendarTick is one dispatch pass over every active event.
func RunCalendarTick(ctx context.Context, pool *pgxpool.Pool, redis *infra.Redis) (scanned int, err error) {
	rows, err := pool.Query(ctx, `
		SELECT id, company_id, created_by, kind, title, description, assignee_id,
		       target_conversation_id, agent_prompt, start_at, end_at, all_day,
		       recurrence, last_fired_at
		  FROM calendar_events
		 WHERE status = 'active'`)
	if err != nil {
		return 0, err
	}
	type rowT struct {
		e         CalendarEventRow
		recRaw    []byte
		lastFired *time.Time
	}
	var batch []rowT
	for rows.Next() {
		var r rowT
		var recRaw []byte
		if err := rows.Scan(&r.e.ID, &r.e.CompanyID, &r.e.CreatedBy, &r.e.Kind, &r.e.Title,
			&r.e.Description, &r.e.AssigneeID, &r.e.TargetConvoID, &r.e.AgentPrompt,
			&r.e.StartAt, &r.e.EndAt, &r.e.AllDay, &recRaw, &r.lastFired); err != nil {
			rows.Close()
			return scanned, err
		}
		r.recRaw = recRaw
		batch = append(batch, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return scanned, err
	}

	now := time.Now()
	for _, r := range batch {
		scanned++
		e := r.e
		if len(r.recRaw) > 0 && string(r.recRaw) != "null" {
			var rule RecurrenceRule
			if err := json.Unmarshal(r.recRaw, &rule); err == nil {
				e.Recurrence = &rule
			}
		}
		var after time.Time
		if r.lastFired != nil {
			after = r.lastFired.Add(time.Nanosecond)
		} else {
			after = e.StartAt
		}
		slot := NextOccurrenceOnOrAfter(e.StartAt, e.Recurrence, after)
		if slot == nil {
			_, _ = pool.Exec(ctx, `UPDATE calendar_events SET status='done', updated_at=NOW() WHERE id=$1`, e.ID)
			continue
		}

		if slot.After(now) {
			continue // not yet due
		}
		lag := now.UnixMilli() - slot.UnixMilli()
		if lag > maxCatchupMS {
			// Outage catch-up cap: skip firing, just advance the cursor.
			_, _ = pool.Exec(ctx, `UPDATE calendar_events SET last_fired_at=$2, updated_at=NOW() WHERE id=$1`, e.ID, *slot)
			continue
		}
		fired, err := dispatchEvent(ctx, pool, redis, e, *slot)
		if err != nil {
			log.Printf("[calendar] dispatch %s: %v", e.ID, err)
			continue
		}
		if fired || true { // skipped/failed also advance the cursor (Node parity)
			_, _ = pool.Exec(ctx, `UPDATE calendar_events SET last_fired_at=$2, updated_at=NOW() WHERE id=$1`, e.ID, *slot)
		}
		if fired && e.Recurrence == nil {
			_, _ = pool.Exec(ctx, `UPDATE calendar_events SET status='done', updated_at=NOW() WHERE id=$1`, e.ID)
		}
	}
	return scanned, nil
}

// StartCalendarDispatcher runs the tick on an interval until ctx cancels
// (calendar.ts startCalendarScheduler parity — default 60s).
func StartCalendarDispatcher(ctx context.Context, pool *pgxpool.Pool, redis *infra.Redis, interval time.Duration) {
	if interval <= 0 {
		interval = time.Minute
	}
	// First tick immediately so a fresh boot fires overdue events fast.
	if _, err := RunCalendarTick(ctx, pool, redis); err != nil {
		log.Printf("[calendar] tick: %v", err)
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := RunCalendarTick(ctx, pool, redis); err != nil {
				log.Printf("[calendar] tick: %v", err)
			}
		}
	}
}

// shortWorkerID is a local short random hex id (avoids importing the
// agent package for its shortID).
func shortWorkerID() string {
	b := make([]byte, 12)
	if _, err := cryptorand.Read(b); err == nil {
		return hex.EncodeToString(b)
	}
	// crypto/rand failure is exceptional; preserve a unique-enough fallback
	// without reintroducing the old time-bit collision pattern.
	return fmt.Sprintf("%x", time.Now().UnixNano())
}

var _ = fmt.Sprintf // keep fmt for future error wrapping

// RunCalendarDispatch fires one event immediately using the same
// idempotent slot writer as the background scheduler.
func RunCalendarDispatch(ctx context.Context, pool *pgxpool.Pool, redis *infra.Redis, e CalendarEventRow, scheduledFor time.Time) (bool, error) {
	return dispatchEvent(ctx, pool, redis, e, scheduledFor)
}
