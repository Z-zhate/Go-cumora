// Calendar REST surface (router.ts /calendar/events parity): list with
// range window + privacy filter, create with co-validated reminders and
// agent_task assignee rules, single get, delete (visibility folded into
// the DELETE so a caller who can't read can't delete). All rejections
// are opaque 404s — never leak "exists but hidden".
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
	"github.com/jackc/pgx/v5/pgxpool"
)

// CalendarEventPayload is the API shape (camelCase, ISO timestamps).
type CalendarEventPayload struct {
	ID                    string          `json:"id"`
	CompanyID             string          `json:"companyId"`
	CreatedBy             string          `json:"createdBy"`
	Kind                  string          `json:"kind"`
	Title                 string          `json:"title"`
	Description           *string         `json:"description"`
	AssigneeID            *string         `json:"assigneeId"`
	TargetConversationID  *string         `json:"targetConversationId"`
	AgentPrompt           *string         `json:"agentPrompt"`
	StartAt               string          `json:"startAt"`
	EndAt                 *string         `json:"endAt"`
	AllDay                bool            `json:"allDay"`
	Recurrence            json.RawMessage `json:"recurrence"`
	Status                string          `json:"status"`
	LastFiredAt           *string         `json:"lastFiredAt"`
	ReminderMinutesBefore *int            `json:"reminderMinutesBefore"`
	ReminderChannel       *string         `json:"reminderChannel"`
	IsPrivate             bool            `json:"isPrivate"`
	CreatedAt             string          `json:"createdAt"`
	UpdatedAt             string          `json:"updatedAt"`
}

const calendarSelect = `id, company_id, created_by, kind, title, description,
  assignee_id, target_conversation_id, agent_prompt, start_at, end_at, all_day,
  recurrence, status, last_fired_at,
  reminder_minutes_before, reminder_channel,
  is_private,
  created_at, updated_at`

// calendarVisibilityClause filters private rows the caller can't see:
// public → company-wide; private → creator/assignee; private + an agent
// on either side → the company owner too (supervisorial visibility).
func calendarVisibilityClause(meIdx, companyIdx int) string {
	return fmt.Sprintf(`(
    is_private = false
    OR created_by = $%d
    OR assignee_id = $%d
    OR (
      EXISTS (SELECT 1 FROM companies WHERE id = $%d AND owner_user_id = $%d)
      AND (
        created_by IN (SELECT id FROM participants WHERE company_id = $%d AND kind = 'agent')
        OR assignee_id IN (SELECT id FROM participants WHERE company_id = $%d AND kind = 'agent')
      )
    )
  )`, meIdx, meIdx, companyIdx, meIdx, companyIdx, companyIdx)
}

// CalendarStore is the DB surface.
type CalendarStore struct {
	Pool  *pgxpool.Pool
	Redis agent.RedisAccess
}

func scanCalendarEvent(row interface {
	Scan(dest ...any) error
}) (*CalendarEventPayload, error) {
	var p CalendarEventPayload
	var startAt, createdAt, updatedAt time.Time
	var endAt, lastFiredAt *time.Time
	if err := row.Scan(&p.ID, &p.CompanyID, &p.CreatedBy, &p.Kind, &p.Title, &p.Description,
		&p.AssigneeID, &p.TargetConversationID, &p.AgentPrompt, &startAt, &endAt, &p.AllDay,
		&p.Recurrence, &p.Status, &lastFiredAt,
		&p.ReminderMinutesBefore, &p.ReminderChannel, &p.IsPrivate,
		&createdAt, &updatedAt); err != nil {
		return nil, err
	}
	p.StartAt = startAt.Format(time.RFC3339)
	if endAt != nil {
		s := endAt.Format(time.RFC3339)
		p.EndAt = &s
	}
	if lastFiredAt != nil {
		s := lastFiredAt.Format(time.RFC3339)
		p.LastFiredAt = &s
	}
	p.CreatedAt = createdAt.Format(time.RFC3339)
	p.UpdatedAt = updatedAt.Format(time.RFC3339)
	return &p, nil
}

// List returns events with an optional [from,to] window. Recurring
// active events stay visible regardless of seed start_at.
func (s *CalendarStore) List(ctx context.Context, companyID, userID string, from, to *time.Time) ([]CalendarEventPayload, error) {
	sql := fmt.Sprintf(`SELECT %s FROM calendar_events
             WHERE company_id = $1 AND %s`, calendarSelect, calendarVisibilityClause(2, 1))
	args := []any{companyID, userID}
	if from != nil {
		args = append(args, *from)
		sql += fmt.Sprintf(` AND (start_at >= $%d OR (recurrence IS NOT NULL AND status = 'active'))`, len(args))
	}
	if to != nil {
		args = append(args, *to)
		sql += fmt.Sprintf(` AND start_at <= $%d`, len(args))
	}
	sql += ` ORDER BY start_at ASC LIMIT 1000`
	rows, err := s.Pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CalendarEventPayload{}
	for rows.Next() {
		p, err := scanCalendarEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

// Get returns one event (tenant + privacy filtered → opaque 404).
func (s *CalendarStore) Get(ctx context.Context, companyID, userID, eventID string) (*CalendarEventPayload, error) {
	row := s.Pool.QueryRow(ctx, fmt.Sprintf(
		`SELECT %s FROM calendar_events
      WHERE id = $1 AND company_id = $2 AND %s LIMIT 1`,
		calendarSelect, calendarVisibilityClause(3, 2)), eventID, companyID, userID)
	p, err := scanCalendarEvent(row)
	if err != nil {
		return nil, fmt.Errorf("event not found")
	}
	return p, nil
}

// CalendarCreateInput is the validated create payload.
type CalendarCreateInput struct {
	Kind                  string
	Title                 string
	Description           *string
	AssigneeID            *string
	TargetConversationID  *string
	AgentPrompt           *string
	StartAt               time.Time
	EndAt                 *time.Time
	AllDay                bool
	Recurrence            json.RawMessage // validated JSON or nil
	Status                string
	ReminderMinutesBefore *int
	ReminderChannel       *string
	IsPrivate             bool
}

// ErrValidation maps to 400 with the message.
type ErrValidation struct{ Msg string }

func (e *ErrValidation) Error() string { return e.Msg }

// ParseCalendarCreate validates the raw request body.
func ParseCalendarCreate(raw map[string]json.RawMessage) (*CalendarCreateInput, error) {
	in := &CalendarCreateInput{Kind: "personal", Status: "active"}
	get := func(k string) (string, bool) {
		v, ok := raw[k]
		if !ok {
			return "", false
		}
		var s string
		if json.Unmarshal(v, &s) != nil {
			return "", true
		}
		return s, true
	}
	str := func(k string) *string {
		if s, ok := get(k); ok && s != "" {
			return &s
		}
		return nil
	}

	if t, ok := get("title"); ok {
		t = strings.TrimSpace(t)
		if len(t) > 200 {
			t = t[:200]
		}
		in.Title = t
	}
	if in.Title == "" {
		return nil, &ErrValidation{"title required"}
	}
	if k, ok := get("kind"); ok && (k == "personal" || k == "agent_task") {
		in.Kind = k
	}
	in.Description = str("description")
	in.AssigneeID = str("assigneeId")
	in.TargetConversationID = str("targetConversationId")
	in.AgentPrompt = str("agentPrompt")

	startStr, _ := get("startAt")
	startStr = strings.TrimSpace(startStr)
	if startStr == "" {
		return nil, &ErrValidation{"startAt must be a valid ISO timestamp"}
	}
	startAt, err := time.Parse(time.RFC3339, startStr)
	if err != nil {
		return nil, &ErrValidation{"startAt must be a valid ISO timestamp"}
	}
	in.StartAt = startAt
	if e, ok := get("endAt"); ok && e != "" {
		if endAt, err := time.Parse(time.RFC3339, e); err == nil {
			in.EndAt = &endAt
		}
	}
	if ad, ok := raw["allDay"]; ok {
		var b bool
		if json.Unmarshal(ad, &b) == nil {
			in.AllDay = b
		}
	}
	if st, ok := get("status"); ok {
		switch st {
		case "active", "paused", "done", "cancelled":
			in.Status = st
		}
	}
	if rawRec, ok := raw["recurrence"]; ok && string(rawRec) != "null" {
		rec, err := parseRecurrence(rawRec)
		if err != nil {
			return nil, err
		}
		in.Recurrence = rec
	}
	// Reminders co-validated: both set or both null.
	if rm, ok := raw["reminderMinutesBefore"]; ok && string(rm) != "null" {
		f := mustFloat(rm)
		n := int(f)
		if f != float64(n) || n < 0 || n > 14*24*60 {
			return nil, &ErrValidation{"reminderMinutesBefore must be a non-negative integer (≤ 2 weeks)"}
		}
		in.ReminderMinutesBefore = &n
	}
	if rc, ok := get("reminderChannel"); ok && rc != "" {
		if rc != "toast" && rc != "email" && rc != "both" {
			return nil, &ErrValidation{"reminderChannel must be toast|email|both"}
		}
		in.ReminderChannel = &rc
	}
	if (in.ReminderMinutesBefore != nil) != (in.ReminderChannel != nil) {
		return nil, &ErrValidation{"reminderMinutesBefore and reminderChannel must both be set or both null"}
	}
	if pv, ok := raw["isPrivate"]; ok {
		var b bool
		if json.Unmarshal(pv, &b) == nil {
			in.IsPrivate = b
		}
	}
	return in, nil
}

func mustFloat(v json.RawMessage) float64 {
	var f float64
	_ = json.Unmarshal(v, &f)
	return f
}

// parseRecurrence validates {freq, interval, byweekday, until, count}.
func parseRecurrence(raw json.RawMessage) (json.RawMessage, error) {
	var r map[string]json.RawMessage
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, &ErrValidation{"recurrence must be an object"}
	}
	var freq string
	if err := json.Unmarshal(r["freq"], &freq); err != nil {
		return nil, &ErrValidation{"recurrence.freq must be daily|weekly|monthly|yearly"}
	}
	if freq != "daily" && freq != "weekly" && freq != "monthly" && freq != "yearly" {
		return nil, &ErrValidation{"recurrence.freq must be daily|weekly|monthly|yearly"}
	}
	out := map[string]any{"freq": freq}
	interval := 1
	if iv, ok := r["interval"]; ok && string(iv) != "null" {
		var n int
		if json.Unmarshal(iv, &n) == nil && n >= 1 {
			interval = n
		}
	}
	out["interval"] = interval
	if bw, ok := r["byweekday"]; ok && string(bw) != "null" {
		var days []int
		if json.Unmarshal(bw, &days) == nil {
			var kept []int
			for _, d := range days {
				if d >= 0 && d <= 6 {
					kept = append(kept, d)
				}
			}
			if len(kept) > 0 {
				out["byweekday"] = kept
			}
		}
	}
	if u, ok := r["until"]; ok && string(u) != "null" {
		var us string
		if json.Unmarshal(u, &us) == nil && strings.TrimSpace(us) != "" {
			if d, err := time.Parse(time.RFC3339, us); err == nil {
				out["until"] = d.Format(time.RFC3339)
			} else {
				return nil, &ErrValidation{"recurrence.until must be a valid ISO timestamp"}
			}
		}
	}
	if c, ok := r["count"]; ok && string(c) != "null" {
		var n int
		if json.Unmarshal(c, &n) != nil || n < 1 {
			return nil, &ErrValidation{"recurrence.count must be a positive integer"}
		}
		out["count"] = n
	}
	b, _ := json.Marshal(out)
	return b, nil
}

// Create inserts an event after agent_task/reference sanity checks.
func (s *CalendarStore) Create(ctx context.Context, companyID, userID string, in *CalendarCreateInput) (*CalendarEventPayload, error) {
	if in.Kind == "agent_task" && in.AssigneeID == nil {
		return nil, &ErrValidation{"agent_task events require an assigneeId"}
	}
	if in.AssigneeID != nil {
		var one int
		if err := s.Pool.QueryRow(ctx,
			`SELECT 1 FROM participants WHERE id = $1 AND company_id = $2 LIMIT 1`,
			*in.AssigneeID, companyID).Scan(&one); err != nil {
			return nil, &ErrValidation{"assigneeId not found in this workspace"}
		}
	}
	if in.TargetConversationID != nil {
		var one int
		if err := s.Pool.QueryRow(ctx,
			`SELECT 1 FROM conversations WHERE id = $1 AND company_id = $2 LIMIT 1`,
			*in.TargetConversationID, companyID).Scan(&one); err != nil {
			return nil, &ErrValidation{"targetConversationId not found in this workspace"}
		}
	}
	id := fmt.Sprintf("ce-%x-%x", time.Now().UnixNano(), time.Now().UnixNano()%0xffff)
	var rec any
	if in.Recurrence != nil {
		rec = string(in.Recurrence)
	}
	row := s.Pool.QueryRow(ctx, fmt.Sprintf(`
		INSERT INTO calendar_events
		  (id, company_id, created_by, kind, title, description, assignee_id,
		   target_conversation_id, agent_prompt, start_at, end_at, all_day,
		   recurrence, status, reminder_minutes_before, reminder_channel,
		   is_private)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13::jsonb,$14,$15,$16,$17)
		RETURNING %s`, calendarSelect),
		id, companyID, userID, in.Kind, in.Title, in.Description, in.AssigneeID,
		in.TargetConversationID, in.AgentPrompt, in.StartAt, in.EndAt, in.AllDay,
		rec, in.Status, in.ReminderMinutesBefore, in.ReminderChannel, in.IsPrivate)
	p, err := scanCalendarEvent(row)
	if err != nil {
		return nil, err
	}
	s.publishCalendar(ctx, "event.created", id, companyID, userID)
	return p, nil
}

// Delete folds the visibility clause into the DELETE (read-gate =
// write-gate). rowCount 0 → opaque 404.
func (s *CalendarStore) Delete(ctx context.Context, companyID, userID, eventID string) error {
	ct, err := s.Pool.Exec(ctx, fmt.Sprintf(
		`DELETE FROM calendar_events
      WHERE id = $1 AND company_id = $2 AND %s`,
		calendarVisibilityClause(3, 2)), eventID, companyID, userID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return fmt.Errorf("event not found")
	}
	s.publishCalendar(ctx, "event.deleted", eventID, companyID, userID)
	return nil
}

func (s *CalendarStore) publishCalendar(ctx context.Context, kind, eventID, companyID, actorID string) {
	if s.Redis == nil {
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"type": "calendar.changed", "kind": kind,
		"eventId": eventID, "companyId": companyID, "actorId": actorID,
	})
	_ = s.Redis.Publish(ctx, "cumora:calendar.events", string(payload))
}
