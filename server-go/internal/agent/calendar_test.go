package agent

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestCalendarCreateList(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, companyID := seedMemoryFixture(t, s, ctx)
	agentB := "agent-b-" + shortID()

	// Create an agent_task assigned to another agent.
	start := time.Now().Add(24 * time.Hour).UTC()
	id, err := CalendarCreate(ctx, s, r, agentID, companyID, CalendarCreateArgs{
		Title: "Standup", StartAt: start, AssigneeID: agentB, Kind: "agent_task",
		Recurrence: map[string]any{"freq": "daily", "interval": 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(id, "evt-") {
		t.Fatalf("event id: %q", id)
	}
	// Private event.
	if _, err := CalendarCreate(ctx, s, r, agentID, companyID, CalendarCreateArgs{
		Title: "Private note", StartAt: start, IsPrivate: true,
	}); err != nil {
		t.Fatal(err)
	}

	// list (own scope: created_by = me → both).
	rows, err := s.CalendarList(ctx, companyID, agentID, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("own list = %d, want 2", len(rows))
	}
	// list --all hides private rows from a non-creator.
	otherID, _ := seedMemoryFixture(t, s, ctx)
	rows, err = s.CalendarList(ctx, companyID, otherID, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("workspace list for non-creator = %d, want 1 (private hidden)", len(rows))
	}

	// Text render.
	out, err := Calendar(ctx, s, companyID, agentID, false, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "2 calendar event(s)") || !strings.Contains(out, "Standup") {
		t.Fatalf("render: %q", out)
	}
	// JSON.
	out, err = Calendar(ctx, s, companyID, agentID, false, "", true)
	if err != nil {
		t.Fatal(err)
	}
	var parsed []CalendarEvent
	if err := json.Unmarshal([]byte(out), &parsed); err != nil || len(parsed) != 2 {
		t.Fatalf("json: %v %+v", err, parsed)
	}
}

func TestCalendarValidationAndDup(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, companyID := seedMemoryFixture(t, s, ctx)
	start := time.Now().Add(time.Hour).UTC()

	// agent_task without assignee → error.
	if _, err := CalendarCreate(ctx, s, r, agentID, companyID, CalendarCreateArgs{
		Title: "Task", StartAt: start, Kind: "agent_task",
	}); err == nil || !strings.Contains(err.Error(), "assignee") {
		t.Fatalf("assignee validation: %v", err)
	}
	// Bad remind channel → error.
	bad := 5
	if _, err := CalendarCreate(ctx, s, r, agentID, companyID, CalendarCreateArgs{
		Title: "X", StartAt: start, RemindMins: &bad, RemindChan: "pigeon",
	}); err == nil {
		t.Fatal("remind-channel validation missing")
	}

	// First create ok; a same-title repeat within 15 min → HELD.
	if _, err := CalendarCreate(ctx, s, r, agentID, companyID, CalendarCreateArgs{
		Title: "Team Sync", StartAt: start,
	}); err != nil {
		t.Fatal(err)
	}
	// A peer agent (same company) repeats the title within 15 min → HELD.
	peerID := "agent-peer-" + shortID()
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		VALUES ($1,$2,'agent','Peer','P','#0f0','avail') ON CONFLICT DO NOTHING`,
		peerID, companyID); err != nil {
		t.Fatal(err)
	}
	_, err := CalendarCreate(ctx, s, r, peerID, companyID, CalendarCreateArgs{
		Title: "  team  sync  ", StartAt: start.Add(time.Hour),
	})
	if err == nil || !strings.Contains(err.Error(), "HELD") {
		t.Fatalf("dup gate: %v", err)
	}
	var count int
	_ = s.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM calendar_events WHERE company_id=$1 AND title='Team Sync'`, companyID).Scan(&count)
	if count != 1 {
		t.Fatalf("duplicate event created: %d", count)
	}
}
