// Calendar CLI mutation helpers (cli.ts cmdCalendar parity): update/edit,
// cancel/delete and dispatch-history reads. The REST CalendarStore has
// the same visibility SQL; these helpers keep the agent CLI tenant-scoped
// and publish calendar.changed after mutations.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/workers"
)

// CalendarUpdate applies the supported Node update flags. Empty updates
// are rejected; privacy is enforced by the visibility predicate.
func CalendarUpdate(ctx context.Context, s *Store, r RedisAccess, me, companyID, eventID string, fields map[string]string, flags map[string]bool) (string, error) {
	sets := []string{}
	args := []any{}
	push := func(column string, value any) {
		args = append(args, value)
		sets = append(sets, fmt.Sprintf("%s=$%d", column, len(args)))
	}
	if v, ok := fields["title"]; ok {
		v = strings.TrimSpace(v)
		if v == "" {
			return "", fmt.Errorf("--title cannot be empty")
		}
		if len(v) > 200 {
			v = v[:200]
		}
		push("title", v)
	}
	if v, ok := fields["description"]; ok {
		if len(v) > 4000 {
			v = v[:4000]
		}
		push("description", v)
	}
	if v, ok := fields["kind"]; ok {
		if v != "personal" && v != "agent_task" {
			return "", fmt.Errorf("--kind must be personal|agent_task")
		}
		push("kind", v)
	}
	if v, ok := fields["assignee"]; ok {
		if v == "" || v == "null" || v == "-" {
			push("assignee_id", nil)
		} else {
			push("assignee_id", v)
		}
	}
	if v, ok := fields["prompt"]; ok {
		if len(v) > 8000 {
			v = v[:8000]
		}
		push("agent_prompt", v)
	}
	if v, ok := fields["in"]; ok {
		if v == "" || v == "null" || v == "-" {
			push("target_conversation_id", nil)
		} else {
			push("target_conversation_id", v)
		}
	}
	if v, ok := fields["at"]; ok {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return "", fmt.Errorf("invalid --at: %s", v)
		}
		push("start_at", t)
	}
	if v, ok := fields["end"]; ok {
		if v == "" || v == "null" || v == "-" {
			push("end_at", nil)
		} else {
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				return "", fmt.Errorf("invalid --end: %s", v)
			}
			push("end_at", t)
		}
	}
	if v, ok := fields["status"]; ok {
		if v != "active" && v != "paused" && v != "done" && v != "cancelled" {
			return "", fmt.Errorf("--status must be active|paused|done|cancelled")
		}
		push("status", v)
	}
	if flags["private"] {
		push("is_private", true)
	} else if flags["public"] {
		push("is_private", false)
	}
	if len(sets) == 0 {
		return "", fmt.Errorf("nothing to update — pass at least one calendar field flag")
	}
	args = append(args, eventID, companyID, me)
	var title, status string
	err := s.Pool.QueryRow(ctx, fmt.Sprintf(`UPDATE calendar_events SET %s, updated_at=NOW() WHERE id=$%d AND company_id=$%d AND (is_private=false OR created_by=$%d OR assignee_id=$%d) RETURNING title,status`, strings.Join(sets, ","), len(args)-2, len(args)-1, len(args), len(args)), args...).Scan(&title, &status)
	if err != nil {
		return "", fmt.Errorf("no event %s", eventID)
	}
	publishCalendarCLI(ctx, r, companyID, "event.updated", eventID, me)
	return fmt.Sprintf("updated %s: %q (%s)", eventID, title, status), nil
}

// CalendarCancel marks an event cancelled; CalendarDelete removes it.
func CalendarCancel(ctx context.Context, s *Store, r RedisAccess, me, companyID, eventID string, deleteRow bool) error {
	query := `UPDATE calendar_events SET status='cancelled',updated_at=NOW() WHERE id=$1 AND company_id=$2 AND (is_private=false OR created_by=$3 OR assignee_id=$3)`
	if deleteRow {
		query = `DELETE FROM calendar_events WHERE id=$1 AND company_id=$2 AND (is_private=false OR created_by=$3 OR assignee_id=$3)`
	}
	res, err := s.Pool.Exec(ctx, query, eventID, companyID, me)
	if err != nil {
		return err
	}
	if res.RowsAffected() == 0 {
		return fmt.Errorf("no event %s", eventID)
	}
	kind := "event.updated"
	if deleteRow {
		kind = "event.deleted"
	}
	publishCalendarCLI(ctx, r, companyID, kind, eventID, me)
	return nil
}

// CalendarDispatches returns Node-compatible dispatch history text/JSON.
func CalendarDispatches(ctx context.Context, s *Store, companyID, eventID string, asJSON bool) (string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id,event_id,scheduled_for,dispatched_at,status,conversation_id,message_id,error FROM calendar_dispatches WHERE event_id=$1 AND EXISTS(SELECT 1 FROM calendar_events WHERE id=$1 AND company_id=$2) ORDER BY scheduled_for DESC LIMIT 200`, eventID, companyID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	type row struct {
		ID, EventID           string
		Scheduled, Dispatched time.Time
		Status                string

		ConversationID, MessageID, Error *string
	}
	out := []row{}
	for rows.Next() {
		var x row
		if err := rows.Scan(&x.ID, &x.EventID, &x.Scheduled, &x.Dispatched, &x.Status, &x.ConversationID, &x.MessageID, &x.Error); err != nil {
			return "", err
		}
		out = append(out, x)
	}
	if asJSON {
		b, _ := json.MarshalIndent(out, "", "  ")
		return string(b), nil
	}
	if len(out) == 0 {
		return fmt.Sprintf("(no dispatches for %s)", eventID), nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d dispatch(es) for %s:\n\n", len(out), eventID)
	for _, x := range out {
		fmt.Fprintf(&b, "  [%s] %s → %s %s", x.Status, x.Scheduled.Format(time.RFC3339), valueString(x.ConversationID, "-"), valueString(x.MessageID, ""))
		if x.Error != nil {
			fmt.Fprintf(&b, " · %s", *x.Error)
		}
		b.WriteByte('\n')
	}
	return strings.TrimSuffix(b.String(), "\n"), nil
}
func valueString(v *string, fallback string) string {
	if v == nil {
		return fallback
	}
	return *v
}
func publishCalendarCLI(ctx context.Context, r RedisAccess, companyID, kind, eventID, actorID string) {
	if r == nil {
		return
	}
	b, _ := json.Marshal(map[string]any{"type": "calendar.changed", "kind": kind, "companyId": companyID, "eventId": eventID, "actorId": actorID})
	_ = r.Publish(ctx, "cumora:calendar.events", string(b))
}

// CalendarRunNow loads a visible event and dispatches its current slot.
// It intentionally reuses workers' exact idempotent implementation so
// CLI run-now and the background scheduler cannot diverge.
func CalendarRunNow(ctx context.Context, s *Store, r RedisAccess, companyID, me, eventID string) (string, error) {
	var e workers.CalendarEventRow
	var recurrence []byte
	err := s.Pool.QueryRow(ctx, `
		SELECT id,company_id,created_by,kind,title,description,assignee_id,
		       target_conversation_id,agent_prompt,start_at,end_at,all_day,
		       recurrence,status,last_fired_at
		  FROM calendar_events
		 WHERE id=$1 AND company_id=$2 AND (is_private=false OR created_by=$3 OR assignee_id=$3)`, eventID, companyID, me).
		Scan(&e.ID, &e.CompanyID, &e.CreatedBy, &e.Kind, &e.Title, &e.Description, &e.AssigneeID,
			&e.TargetConvoID, &e.AgentPrompt, &e.StartAt, &e.EndAt, &e.AllDay, &recurrence, &e.Status, &e.LastFiredAt)
	if err != nil {
		return "", fmt.Errorf("no event %s", eventID)
	}
	if len(recurrence) > 0 && string(recurrence) != "null" {
		var rule workers.RecurrenceRule
		if json.Unmarshal(recurrence, &rule) == nil {
			e.Recurrence = &rule
		}
	}
	fired, err := workers.RunCalendarDispatch(ctx, s.Pool, r, e, time.Now())
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("dispatched %s: fired=%t", eventID, fired), nil
}
