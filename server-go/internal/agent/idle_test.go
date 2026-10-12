package agent

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPickIdleAgent(t *testing.T) {
	s, _, ctx := testStack(t)
	agentID, companyID := seedMemoryFixture(t, s, ctx)

	// Fresh agent never spoke → immediately pickable.
	got, err := PickIdleAgent(ctx, s.Pool, companyID, 25)
	if err != nil || got == nil || got.ID != agentID {
		t.Fatalf("pick: %v %+v", err, got)
	}

	// Agent spoke recently → not pickable within the quiet window.
	convoID := "convo-idle-" + shortID()
	human := "human-idle-" + shortID()
	// The human needs a participants row BEFORE the conversation: the members
	// projection trigger FKs participants(id, company_id).
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO participants (id, company_id, kind, name, initial, avatar_bg, status)
		 VALUES ($1,$2,'human','Idle Human','H','#00f','avail') ON CONFLICT DO NOTHING`,
		human, companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO conversations (id, kind, title, members, company_id)
		 VALUES ($1,'direct','idle',$2::jsonb,$3)`, convoID, []string{agentID, human}, companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.Pool.Exec(ctx, `DELETE FROM conversations WHERE id=$1`, convoID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM participants WHERE id=$1 AND company_id=$2`, human, companyID)
	})
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO messages (id, conversation_id, author_id, kind, body, sequence, company_id, created_at)
		 VALUES ('m-idle-x', $1, $2, 'text', 'hi', 1, $3, NOW())`, convoID, agentID, companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = s.Pool.Exec(ctx, `DELETE FROM messages WHERE id='m-idle-x'`) })
	got, err = PickIdleAgent(ctx, s.Pool, companyID, 25)
	if err != nil {
		t.Fatal(err)
	}
	if got != nil && got.ID == agentID {
		t.Fatalf("recently-spoke agent must be skipped: %+v", got)
	}
}

func TestRenderAgendaBrief(t *testing.T) {
	desc := "ship it fast"
	agenda := AgentAgenda{
		Cards: []AgendaCard{{
			ID: "card-1", BoardTitle: "B", ColumnTitle: "Todo",
			Title: "do the thing", Assigned: true, Description: &desc,
		}},
		Events: []AgendaEvent{{ID: "cal-1", Title: "standup"}},
	}
	out := RenderAgendaBrief(agenda, "focus on card-1")
	for _, want := range []string{
		"comes from your own agenda",
		"Focus from agenda triage: focus on card-1",
		"Your active Kanban cards (1)",
		"assigned to you",
		"ship it fast",
		"cgpool kanban show",
		"Calendar events in your current slot (1)",
		"standup",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("brief missing %q:\n%s", want, out)
		}
	}
	// Empty agenda → just the preamble, no per-item sections.
	out = RenderAgendaBrief(AgentAgenda{}, "")
	if strings.Contains(out, "Your active Kanban cards") || strings.Contains(out, "Calendar events in your current slot") {
		t.Fatalf("empty brief leaked sections:\n%s", out)
	}
}

func TestIdleSchedulerTick(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, companyID := seedMemoryFixture(t, s, ctx)
	sink := &mentionSink{}
	classifierCalls := 0
	sch := &IdleScheduler{
		Pool: s.Pool, Redis: r, Sink: sink,
		Classifier: func(_ context.Context, _ AgentAgenda) (bool, string, bool) {
			classifierCalls++
			return false, "", false // healthy skip
		},
	}
	if err := sch.RunIdleTick(ctx); err != nil {
		t.Fatal(err)
	}
	if classifierCalls == 0 {
		t.Fatal("classifier never invoked for non-empty agenda")
	}
	_ = agentID
	_ = companyID
	_ = time.Now
}
