package workers

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func calTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("MIGRATE_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://root:root@192.168.10.241:5432/cumora_poc?sslmode=disable"
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("pgxpool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func TestNextOccurrenceOnOrAfter(t *testing.T) {
	start := time.Date(2026, 8, 20, 9, 0, 0, 0, time.UTC)

	// One-shot in the future → start itself.
	if got := NextOccurrenceOnOrAfter(start, nil, start.Add(-time.Hour)); got == nil || !got.Equal(start) {
		t.Fatalf("one-shot future: %v", got)
	}
	// One-shot past → null.
	if got := NextOccurrenceOnOrAfter(start, nil, start.Add(time.Hour)); got != nil {
		t.Fatalf("one-shot past must be nil, got %v", got)
	}

	// Daily recurrence from a past seed → next slot after `after`.
	rule := &RecurrenceRule{Freq: "daily", Interval: 1}
	after := start.Add(3 * 24 * time.Hour)
	got := NextOccurrenceOnOrAfter(start, rule, after)
	if got == nil || !got.Equal(after) {
		t.Fatalf("daily: got %v want %v", got, after)
	}

	// Weekly with byweekday: seed Monday, scan from Wednesday same week →
	// next allowed weekday hit.
	monday := time.Date(2026, 8, 17, 10, 0, 0, 0, time.UTC)                    // Monday
	wr := &RecurrenceRule{Freq: "weekly", Interval: 1, ByWeekday: []int{1, 3}} // Mon+Wed
	got = NextOccurrenceOnOrAfter(monday, wr, monday.Add(2*24*time.Hour))      // Wed 10:00
	if got == nil || got.Weekday() != time.Wednesday {
		t.Fatalf("weekly byweekday: got %v", got)
	}

	// count exhausted.
	c := 1
	cr := &RecurrenceRule{Freq: "daily", Interval: 1, Count: &c}
	if got := NextOccurrenceOnOrAfter(start, cr, start.Add(time.Hour)); got != nil {
		t.Fatalf("count exhausted must be nil, got %v", got)
	}

	// until passed.
	u := start.Add(-time.Hour).Format(time.RFC3339)
	ur := &RecurrenceRule{Freq: "daily", Interval: 1, Until: u}
	if got := NextOccurrenceOnOrAfter(start, ur, start); got != nil {
		t.Fatalf("until exceeded must be nil, got %v", got)
	}
}

func TestCalendarTickDispatchesDueEvent(t *testing.T) {
	pool := calTestPool(t)
	ctx := context.Background()
	ns := time.Now().UnixNano()
	companyID, agentID, humanID := "c-"+t.Name()+fmtInt(ns), "agent-cal-"+fmtInt(ns), "human-cal-"+fmtInt(ns)
	convoID := "convo-cal-" + fmtInt(ns)

	seeds := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO companies (id,name,slug) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, []any{companyID, "Cal", companyID}},
		{`INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status) VALUES
		  ($1,$2,'agent','Cal Agent','C','#f00','avail'),($3,$2,'human','Human','H','#00f','avail')
		  ON CONFLICT DO NOTHING`, []any{agentID, companyID, humanID}},
		{`INSERT INTO conversations (id,kind,title,members,company_id) VALUES ($1,'direct','cal',$2::jsonb,$3)`,
			[]any{convoID, []string{agentID, humanID}, companyID}},
		{`INSERT INTO conversation_counters (conversation_id,next_sequence) VALUES ($1,1) ON CONFLICT DO NOTHING`, []any{convoID}},
		{`INSERT INTO calendar_events (id, company_id, created_by, kind, title, assignee_id,
		   target_conversation_id, agent_prompt, start_at, status)
		  VALUES ($1,$2,$3,'agent_task','standup notes',$4,$5,'summarize the standup', NOW() - INTERVAL '1 minute', 'active')`,
			[]any{"cal-" + fmtInt(ns), companyID, humanID, agentID, convoID}},
	}
	for _, s := range seeds {
		if _, err := pool.Exec(ctx, s.q, s.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM calendar_dispatches WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM calendar_events WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM messages WHERE conversation_id=$1`, convoID)
		_, _ = pool.Exec(ctx, `DELETE FROM conversations WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM participants WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
	})

	scanned, err := RunCalendarTick(ctx, pool, nil)
	if err != nil {
		t.Fatal(err)
	}
	if scanned < 1 {
		t.Fatalf("scanned=%d, want >=1", scanned)
	}

	// System message posted by 'calendar' with the typed payload.
	var body string
	if err := pool.QueryRow(ctx, `
		SELECT m.body FROM messages m
		 WHERE m.conversation_id=$1 AND m.author_id='calendar' AND m.kind='system'
		 ORDER BY m.sequence DESC LIMIT 1`, convoID).Scan(&body); err != nil {
		t.Fatalf("dispatch message missing: %v", err)
	}
	if !strings.Contains(body, `"kind":"calendar_event"`) || !strings.Contains(body, "standup") {
		t.Fatalf("body: %q", body)
	}

	// Dispatch row recorded.
	var status string
	if err := pool.QueryRow(ctx,
		`SELECT status FROM calendar_dispatches WHERE event_id=$1`, "cal-"+fmtInt(ns)).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "dispatched" {
		t.Fatalf("status=%q", status)
	}

	// One-shot non-recurring event is now 'done'.
	var st string
	if err := pool.QueryRow(ctx,
		`SELECT status FROM calendar_events WHERE id=$1`, "cal-"+fmtInt(ns)).Scan(&st); err != nil {
		t.Fatal(err)
	}
	if st != "done" {
		t.Fatalf("event status=%q, want done", st)
	}
}

func fmtInt(n int64) string {
	return strings.TrimSpace(strings.ReplaceAll(time.Unix(0, n).Format("150405.000000000"), ".", ""))
}
