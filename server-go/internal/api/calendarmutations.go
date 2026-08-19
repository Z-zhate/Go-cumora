// Calendar PATCH/run-now/dispatch history (router.ts parity). The
// visibility predicate is reused for every read/write path so a private
// event cannot be modified or inspected by an unauthorized member.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
	"github.com/jackc/pgx/v5"
)

// Update applies a partial event patch and returns the updated event.
func (s *CalendarStore) Update(ctx context.Context, companyID, userID, eventID string, raw map[string]json.RawMessage) (*CalendarEventPayload, error) {
	// Visibility gate first; missing and private are identical.
	var one int
	if err := s.Pool.QueryRow(ctx, fmt.Sprintf(`
		SELECT 1 FROM calendar_events
		 WHERE id = $1 AND company_id = $2 AND %s LIMIT 1`,
		calendarVisibilityClause(3, 2)), eventID, companyID, userID).Scan(&one); err != nil {
		return nil, fmt.Errorf("event not found")
	}
	sets := []string{}
	args := []any{}
	push := func(column string, value any, cast ...string) {
		args = append(args, value)
		suffix := ""
		if len(cast) > 0 {
			suffix = cast[0]
		}
		sets = append(sets, fmt.Sprintf("%s = $%d%s", column, len(args), suffix))
	}
	getString := func(key string) (string, bool) {
		v, ok := raw[key]
		if !ok {
			return "", false
		}
		var x string
		if json.Unmarshal(v, &x) != nil {
			return "", true
		}
		return x, true
	}
	if v, ok := getString("title"); ok {
		t := strings.TrimSpace(v)
		if t == "" {
			return nil, &ErrValidation{"title cannot be empty"}
		}
		if len(t) > 200 {
			t = t[:200]
		}
		push("title", t)
	}
	if v, ok := raw["kind"]; ok {
		var k string
		if json.Unmarshal(v, &k) != nil || (k != "personal" && k != "agent_task") {
			return nil, &ErrValidation{"invalid kind"}
		}
		push("kind", k)
	}
	if v, ok := raw["description"]; ok {
		if string(v) == "null" {
			push("description", nil)
		} else {
			var x string
			_ = json.Unmarshal(v, &x)
			if len(x) > 4000 {
				x = x[:4000]
			}
			push("description", x)
		}
	}
	if v, ok := raw["assigneeId"]; ok {
		if string(v) == "null" {
			push("assignee_id", nil)
		} else {
			var x string
			_ = json.Unmarshal(v, &x)
			push("assignee_id", strings.TrimSpace(x))
		}
	}
	if v, ok := raw["targetConversationId"]; ok {
		if string(v) == "null" {
			push("target_conversation_id", nil)
		} else {
			var x string
			_ = json.Unmarshal(v, &x)
			push("target_conversation_id", strings.TrimSpace(x))
		}
	}
	if v, ok := raw["agentPrompt"]; ok {
		if string(v) == "null" {
			push("agent_prompt", nil)
		} else {
			var x string
			_ = json.Unmarshal(v, &x)
			if len(x) > 8000 {
				x = x[:8000]
			}
			push("agent_prompt", x)
		}
	}
	if v, ok := raw["startAt"]; ok {
		var x string
		_ = json.Unmarshal(v, &x)
		d, err := time.Parse(time.RFC3339, x)
		if err != nil {
			return nil, &ErrValidation{"invalid startAt"}
		}
		push("start_at", d)
	}
	if v, ok := raw["endAt"]; ok {
		if string(v) == "null" {
			push("end_at", nil)
		} else {
			var x string
			_ = json.Unmarshal(v, &x)
			d, err := time.Parse(time.RFC3339, x)
			if err != nil {
				return nil, &ErrValidation{"invalid endAt"}
			}
			push("end_at", d)
		}
	}
	if v, ok := raw["allDay"]; ok {
		var b bool
		if json.Unmarshal(v, &b) == nil {
			push("all_day", b)
		}
	}
	if v, ok := raw["recurrence"]; ok {
		if string(v) == "null" {
			push("recurrence", nil, "::jsonb")
		} else {
			rec, err := parseRecurrence(v)
			if err != nil {
				return nil, err
			}
			push("recurrence", string(rec), "::jsonb")
		}
	}
	if v, ok := raw["status"]; ok {
		var st string
		if json.Unmarshal(v, &st) != nil || (st != "active" && st != "paused" && st != "done" && st != "cancelled") {
			return nil, &ErrValidation{"invalid status"}
		}
		push("status", st)
	}
	if v, ok := raw["reminderMinutesBefore"]; ok {
		if string(v) == "null" {
			push("reminder_minutes_before", nil)
		} else {
			var n int
			if json.Unmarshal(v, &n) != nil || n < 0 || n > 14*24*60 {
				return nil, &ErrValidation{"reminderMinutesBefore must be a non-negative integer (≤ 2 weeks)"}
			}
			push("reminder_minutes_before", n)
		}
	}
	if v, ok := raw["reminderChannel"]; ok {
		if string(v) == "null" {
			push("reminder_channel", nil)
		} else {
			var ch string
			_ = json.Unmarshal(v, &ch)
			if ch != "toast" && ch != "email" && ch != "both" {
				return nil, &ErrValidation{"reminderChannel must be toast|email|both"}
			}
			push("reminder_channel", ch)
		}
	}
	if v, ok := raw["isPrivate"]; ok {
		var b bool
		if json.Unmarshal(v, &b) == nil {
			push("is_private", b)
		}
	}
	if len(sets) == 0 {
		return nil, &ErrValidation{"no updatable fields"}
	}
	sets = append(sets, "updated_at = NOW()")
	args = append(args, eventID, companyID)
	row := s.Pool.QueryRow(ctx, fmt.Sprintf(`UPDATE calendar_events SET %s WHERE id = $%d AND company_id = $%d RETURNING %s`, strings.Join(sets, ", "), len(args)-1, len(args), calendarSelect), args...)
	p, err := scanCalendarEvent(row)
	if err != nil {
		return nil, fmt.Errorf("event not found")
	}
	s.publishCalendar(ctx, "event.updated", eventID, companyID, userID)
	return p, nil
}

// CalendarDispatchRow is the dispatch history payload.
type CalendarDispatchRow struct {
	ID             string  `json:"id"`
	EventID        string  `json:"eventId"`
	ScheduledFor   string  `json:"scheduledFor"`
	DispatchedAt   string  `json:"dispatchedAt"`
	Status         string  `json:"status"`
	ConversationID *string `json:"conversationId"`
	MessageID      *string `json:"messageId"`
	Error          *string `json:"error"`
}

// Dispatches returns up to 200 newest dispatch records after the same
// event visibility gate.
func (s *CalendarStore) Dispatches(ctx context.Context, companyID, userID, eventID string) ([]CalendarDispatchRow, error) {
	var one int
	if err := s.Pool.QueryRow(ctx, fmt.Sprintf(`SELECT 1 FROM calendar_events WHERE id=$1 AND company_id=$2 AND %s LIMIT 1`, calendarVisibilityClause(3, 2)), eventID, companyID, userID).Scan(&one); err != nil {
		return nil, fmt.Errorf("event not found")
	}
	rows, err := s.Pool.Query(ctx, `SELECT id,event_id,scheduled_for,dispatched_at,status,conversation_id,message_id,error FROM calendar_dispatches WHERE event_id=$1 AND company_id=$2 ORDER BY scheduled_for DESC LIMIT 200`, eventID, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CalendarDispatchRow{}
	for rows.Next() {
		var d CalendarDispatchRow
		var scheduled, dispatched time.Time
		if err := rows.Scan(&d.ID, &d.EventID, &scheduled, &dispatched, &d.Status, &d.ConversationID, &d.MessageID, &d.Error); err != nil {
			return nil, err
		}
		d.ScheduledFor = scheduled.Format(time.RFC3339)
		d.DispatchedAt = dispatched.Format(time.RFC3339)
		out = append(out, d)
	}
	return out, rows.Err()
}

// RunNow creates the same deduplicated dispatch slot as the scheduler.
// Personal events are recorded as skipped. Agent tasks post into the
// explicit target conversation, or the newest conversation containing
// both creator and assignee, using the shared atomic message writer.
func (s *CalendarStore) RunNow(ctx context.Context, companyID, userID, eventID string, a *agent.Store) (map[string]any, error) {
	var e struct {
		ID, CompanyID, CreatedBy, Kind, Title         string
		AssigneeID, TargetConversationID, AgentPrompt *string
	}
	if err := s.Pool.QueryRow(ctx, fmt.Sprintf(`SELECT id,company_id,created_by,kind,title,assignee_id,target_conversation_id,agent_prompt FROM calendar_events WHERE id=$1 AND company_id=$2 AND %s`, calendarVisibilityClause(3, 2)), eventID, companyID, userID).Scan(&e.ID, &e.CompanyID, &e.CreatedBy, &e.Kind, &e.Title, &e.AssigneeID, &e.TargetConversationID, &e.AgentPrompt); err != nil {
		return nil, fmt.Errorf("event not found")
	}
	now := time.Now().UTC()
	scheduledFor := now.Truncate(time.Minute)
	dispatchID := fmt.Sprintf("cd-%x", time.Now().UnixNano())
	var claimed string
	if err := s.Pool.QueryRow(ctx, `INSERT INTO calendar_dispatches(id,event_id,company_id,scheduled_for,status) VALUES($1,$2,$3,$4,'pending') ON CONFLICT(event_id,scheduled_for) DO NOTHING RETURNING id`, dispatchID, eventID, companyID, scheduledFor).Scan(&claimed); err != nil {
		if err == pgx.ErrNoRows {
			return map[string]any{"status": "duplicate"}, nil
		}
		return nil, err
	}
	if e.Kind != "agent_task" || e.AssigneeID == nil || *e.AssigneeID == "" {
		_, _ = s.Pool.Exec(ctx, `UPDATE calendar_dispatches SET status='skipped',error=$2 WHERE id=$1`, claimed, "personal event or no assignee")
		s.publishCalendar(ctx, "event.dispatched", eventID, companyID, userID)
		return map[string]any{"status": "skipped"}, nil
	}
	if a == nil {
		_, _ = s.Pool.Exec(ctx, `UPDATE calendar_dispatches SET status='failed',error=$2 WHERE id=$1`, claimed, "agent store unavailable")
		return map[string]any{"status": "failed", "error": "agent store unavailable"}, nil
	}
	convo := e.TargetConversationID
	if convo == nil || *convo == "" {
		var c string
		if err := s.Pool.QueryRow(ctx, `SELECT id FROM conversations WHERE company_id=$1 AND members @> jsonb_build_array($2::text) AND members @> jsonb_build_array($3::text) ORDER BY updated_at DESC LIMIT 1`, companyID, e.CreatedBy, *e.AssigneeID).Scan(&c); err == nil {
			convo = &c
		}
	}
	if convo == nil || *convo == "" {
		_, _ = s.Pool.Exec(ctx, `UPDATE calendar_dispatches SET status='skipped',error=$2 WHERE id=$1`, claimed, "no target conversation")
		return map[string]any{"status": "skipped", "error": "no target conversation"}, nil
	}
	body := fmt.Sprintf("Calendar event: %s", e.Title)
	if e.AgentPrompt != nil && *e.AgentPrompt != "" {
		body += "\n\n" + *e.AgentPrompt
	}
	seq, err := a.SendMessage(ctx, *convo, *e.AssigneeID, body)
	if err != nil {
		msg := err.Error()
		_, _ = s.Pool.Exec(ctx, `UPDATE calendar_dispatches SET status='failed',error=$2,conversation_id=$3 WHERE id=$1`, claimed, msg, *convo)
		return map[string]any{"status": "failed", "error": msg, "conversationId": *convo}, nil
	}
	var messageID string
	if err := s.Pool.QueryRow(ctx, `SELECT id FROM messages WHERE conversation_id=$1 AND author_id=$2 AND sequence=$3`, *convo, *e.AssigneeID, seq).Scan(&messageID); err != nil {
		messageID = fmt.Sprintf("seq-%d", seq)
	}
	_, _ = s.Pool.Exec(ctx, `UPDATE calendar_events SET last_fired_at=NOW(), updated_at=NOW() WHERE id=$1`, eventID)
	_, _ = s.Pool.Exec(ctx, `UPDATE calendar_dispatches SET status='dispatched',conversation_id=$2,message_id=$3 WHERE id=$1`, claimed, *convo, messageID)
	s.publishCalendar(ctx, "event.dispatched", eventID, companyID, userID)
	return map[string]any{"status": "dispatched", "messageId": messageID, "conversationId": *convo}, nil
}
