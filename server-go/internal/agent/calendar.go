// cumora calendar — events (cli.ts cmdCalendar parity): list
// (tenant + visibility scope) and create (validation, the same two-layer
// anti-duplicate shape as doc create: tenant claim + 15-minute same-
// title gate, private rows exempt).
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// CalendarEvent is one event row.
type CalendarEvent struct {
	ID                     string          `json:"id"`
	Title                  string          `json:"title"`
	Kind                   string          `json:"kind"`
	Status                 string          `json:"status"`
	AssigneeID             *string         `json:"assignee_id"`
	StartAt                time.Time       `json:"start_at"`
	Recurrence             json.RawMessage `json:"recurrence"`
	TargetConversationID   *string         `json:"target_conversation_id"`
	IsPrivate              bool            `json:"is_private"`
}

// CalendarList returns the events the caller can see: assigned/created
// by the caller, or (with all=true) the whole workspace minus private
// rows the caller can't read.
func (s *Store) CalendarList(ctx context.Context, companyID, me string, all bool, status string) ([]CalendarEvent, error) {
	query := `
		SELECT id, title, kind, status, assignee_id, start_at, recurrence,
		       target_conversation_id, is_private
		  FROM calendar_events WHERE company_id = $1`
	args := []any{companyID}
	if all {
		args = append(args, me)
		query += fmt.Sprintf(` AND (is_private = false OR created_by = $%d OR assignee_id = $%d)`, len(args), len(args))
	} else {
		args = append(args, me)
		query += fmt.Sprintf(` AND (assignee_id = $%d OR created_by = $%d)`, len(args), len(args))
	}
	if status != "" {
		args = append(args, status)
		query += fmt.Sprintf(` AND status = $%d`, len(args))
	}
	query += ` ORDER BY start_at ASC LIMIT 200`

	rows, err := s.Pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CalendarEvent
	for rows.Next() {
		var e CalendarEvent
		if err := rows.Scan(&e.ID, &e.Title, &e.Kind, &e.Status, &e.AssigneeID,
			&e.StartAt, &e.Recurrence, &e.TargetConversationID, &e.IsPrivate); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// CalendarCreateArgs is the create surface.
type CalendarCreateArgs struct {
	Title        string
	StartAt      time.Time
	AssigneeID   string
	AgentPrompt  string
	TargetConvo  string
	Kind         string
	Recurrence   map[string]any // freq/interval/byweekday/until/count
	RemindMins   *int
	RemindChan   string
	IsPrivate    bool
	Force        bool
}

// CalendarCreate validates and creates an event under the tenant claim
// + 15-minute same-title gate (private events exempt on both sides).
func CalendarCreate(ctx context.Context, s *Store, r RedisAccess, me, companyID string, args CalendarCreateArgs) (string, error) {
	if strings.TrimSpace(args.Title) == "" {
		return "", fmt.Errorf("usage: calendar create \"<title>\" --at <iso>")
	}
	title := strings.TrimSpace(args.Title)
	kind := args.Kind
	if kind == "" {
		kind = "personal"
		if args.AssigneeID != "" || args.AgentPrompt != "" {
			kind = "agent_task"
		}
	}
	if kind != "personal" && kind != "agent_task" {
		return "", fmt.Errorf("--kind must be personal|agent_task")
	}
	if kind == "agent_task" && args.AssigneeID == "" {
		return "", fmt.Errorf("agent_task events need an --assignee")
	}
	if args.RemindMins != nil && args.RemindChan == "" {
		args.RemindChan = "toast"
	}
	if args.RemindChan != "" && args.RemindChan != "toast" && args.RemindChan != "email" && args.RemindChan != "both" {
		return "", fmt.Errorf("--remind-channel must be toast|email|both")
	}

	// In-flight tenant claim.
	claim, err := ClaimWork(ctx, r, "tenant:"+companyID, me, "calendar-create", title, 5*time.Minute)
	if err != nil {
		return "", err
	}
	if !claim.Accepted {
		return "", fmt.Errorf("%s", duplicateWorkMessage(claim.Existing))
	}
	defer ReleaseWork(ctx, r, "tenant:"+companyID, me, "calendar-create", title)

	// 15-minute same-title gate (private exempt — no leak of a peer's
	// private title through a HELD envelope).
	if !args.IsPrivate {
		norm := NormalizeWorkSubject(title)
		holdScope := "calendar-create:" + norm
		forceArmed := args.Force
		if forceArmed {
			_, armed := r.ConsumeHold(ctx, me, holdScope)
			forceArmed = armed
		}
		if !forceArmed {
			var dupID, dupTitle, dupBy string
			err := s.Pool.QueryRow(ctx, `
				SELECT id, title, created_by FROM calendar_events
				 WHERE company_id = $1 AND created_by <> $2 AND is_private = false
				   AND created_at > NOW() - INTERVAL '15 minutes'
				 ORDER BY created_at DESC LIMIT 1`, companyID, me).Scan(&dupID, &dupTitle, &dupBy)
			if err == nil && NormalizeWorkSubject(dupTitle) == norm {
				r.RecordHold(ctx, me, holdScope, 0)
				return "", fmt.Errorf("HELD — event NOT created. %s already scheduled %q (%s) — a second copy is duplicate clutter. If you GENUINELY need a separate event, rerun with --force.", dupBy, dupTitle, dupID)
			}
		}
	}

	recurrenceJSON := "null"
	if args.Recurrence != nil {
		b, _ := json.Marshal(args.Recurrence)
		recurrenceJSON = string(b)
	}
	id := "evt-" + shortID()
	_, err = s.Pool.Exec(ctx, `
		INSERT INTO calendar_events
		  (id, company_id, created_by, kind, title, assignee_id,
		   target_conversation_id, agent_prompt, start_at, recurrence,
		   reminder_minutes_before, reminder_channel, status, is_private)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10::jsonb,$11,$12,'active',$13)`,
		id, companyID, me, kind, title, nilIfEmpty(args.AssigneeID),
		nilIfEmpty(args.TargetConvo), nilIfEmpty(args.AgentPrompt), args.StartAt,
		recurrenceJSON, args.RemindMins, nilIfEmpty(args.RemindChan), args.IsPrivate)
	if err != nil {
		return "", err
	}
	payload, _ := json.Marshal(map[string]any{
		"type": "calendar.changed", "kind": "event.created",
		"companyId": companyID, "eventId": id, "actorId": me,
	})
	_ = r.Publish(ctx, "cumora:calendar.events", string(payload))
	return id, nil
}

// Calendar renders the list (text or JSON).
func Calendar(ctx context.Context, s *Store, companyID, me string, all bool, status string, asJSON bool) (string, error) {
	rows, err := s.CalendarList(ctx, companyID, me, all, status)
	if err != nil {
		return "", err
	}
	if asJSON {
		out, _ := json.MarshalIndent(rows, "", "  ")
		return string(out), nil
	}
	if len(rows) == 0 {
		scope := ""
		if all {
			scope = " [workspace]"
		}
		return fmt.Sprintf("(no calendar events for %s%s)", me, scope), nil
	}
	var b strings.Builder
	scope := ""
	if all {
		scope = " in workspace"
	}
	fmt.Fprintf(&b, "%d calendar event(s)%s:\n\n", len(rows), scope)
	for _, e := range rows {
		rep := "one-shot"
		if len(e.Recurrence) > 0 && string(e.Recurrence) != "null" {
			var rec struct {
				Freq     string `json:"freq"`
				Interval int    `json:"interval"`
			}
			_ = json.Unmarshal(e.Recurrence, &rec)
			iv := rec.Interval
			if iv < 1 {
				iv = 1
			}
			rep = fmt.Sprintf("every %d %s", iv, rec.Freq)
		}
		who := ""
		if e.AssigneeID != nil {
			who = " → @" + *e.AssigneeID
		}
		lock := ""
		if e.IsPrivate {
			lock = " 🔒"
		}
		id := e.ID
		if len(id) > 14 {
			id = id[:14]
		}
		fmt.Fprintf(&b, "  [%-7s] %-15s %s · %s%s%s  %s\n",
			e.Status, id, e.StartAt.UTC().Format("2006-01-02T15:04"), rep, who, lock, e.Title)
	}
	return b.String(), nil
}
