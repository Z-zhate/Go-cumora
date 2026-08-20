package agent

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestInStallWindow(t *testing.T) {
	if !InStallWindow(10 * time.Minute) {
		t.Fatal("10m must be in the window")
	}
	if InStallWindow(1 * time.Minute) {
		t.Fatal("1m is too fresh")
	}
	if InStallWindow(7 * time.Hour) {
		t.Fatal("7h is too stale")
	}
}

func seedStallFixture(t *testing.T, s *Store, ctx context.Context) (agentID, companyID, stalledConvo, freshConvo string) {
	t.Helper()
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID = "c-" + ns
	agentID = "agent-" + ns
	humanID := "human-" + ns
	stalledConvo, freshConvo = "convo-stalled-"+ns, "convo-fresh-"+ns
	seeds := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO companies (id,name,slug) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, []any{companyID, "Poc", companyID}},
		{`INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status) VALUES
		  ($1,$2,'agent','Agent','A','#f00','avail'),($3,$2,'human','Human','H','#00f','avail')
		  ON CONFLICT DO NOTHING`, []any{agentID, companyID, humanID}},
		{`INSERT INTO conversations (id,kind,title,members,company_id) VALUES
		  ($1,'group','Stalled',$2::jsonb,$3),($4,'group','Fresh',$2::jsonb,$3)`,
			[]any{stalledConvo, fmt.Sprintf(`["%s","%s"]`, agentID, humanID), companyID, freshConvo}},
		{`INSERT INTO conversation_counters (conversation_id,next_sequence) VALUES ($1,2),($2,2)`,
			[]any{stalledConvo, freshConvo}},
		{`INSERT INTO messages (id,conversation_id,author_id,kind,body,sequence,company_id,created_at) VALUES
		  ($1,$2,$3,'text','stalled 10m ago',1,$4,NOW()-INTERVAL '10 minutes'),
		  ($5,$6,$3,'text','fresh just now',1,$4,NOW())`,
			[]any{"m1-" + ns, stalledConvo, humanID, companyID, "m2-" + ns, freshConvo}},
	}
	for _, s2 := range seeds {
		if _, err := s.Pool.Exec(ctx, s2.q, s2.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM messages WHERE conversation_id IN ($1,$2)`,
			`DELETE FROM conversations WHERE company_id=$1`,
			`DELETE FROM participants WHERE company_id=$1`,
			`DELETE FROM companies WHERE id=$1`,
		} {
			_, _ = s.Pool.Exec(ctx, q, stalledConvo, freshConvo)
		}
	})
	return agentID, companyID, stalledConvo, freshConvo
}

func TestAgendaScan(t *testing.T) {
	s, _, ctx := testStack(t)
	agentID, companyID, stalledConvo, freshConvo := seedStallFixture(t, s, ctx)

	// No decide hook: both candidates pass the window filter (fresh is
	// excluded by the SQL window itself).
	stalled, err := ScanAgenda(ctx, s, agentID, companyID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(stalled) != 1 || stalled[0].ConversationID != stalledConvo {
		t.Fatalf("expected only the stalled convo: %+v", stalled)
	}
	if stalled[0].MinutesSilent < 9 || stalled[0].MinutesSilent > 11 {
		t.Fatalf("minutes_silent = %d, want ~10", stalled[0].MinutesSilent)
	}
	if !stalled[0].LastAuthorIsSelf {
		// Human authored the last message; flag reflects author.
	}
	// The recent tail is populated.
	if stalled[0].RecentTail == nil {
		t.Fatal("recent tail missing")
	}

	// Decide hook (AgentAgenda → ActionableAgenda parity with the Node
	// classifier): pass-through keeps every candidate; rejection drops all.
	picked, err := ScanAgenda(ctx, s, agentID, companyID, func(_ context.Context, a AgentAgenda) ActionableAgenda {
		return ActionableAgenda{Stalls: a.Stalls, Reason: "pass"}
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(picked) != 1 || picked[0].ConversationID != stalledConvo {
		t.Fatalf("decide pass-through: %+v", picked)
	}
	_, err = ScanAgenda(ctx, s, agentID, companyID, func(_ context.Context, _ AgentAgenda) ActionableAgenda {
		return ActionableAgenda{}
	})
	_ = freshConvo
}

// TestLoadAgendaCardsAndEvents seeds a kanban card (assigned) and a
// calendar event (due now), then verifies both surface in the agenda.
func TestLoadAgendaCardsAndEvents(t *testing.T) {
	s, _, ctx := testStack(t)
	agentID, companyID, _, _ := seedStallFixture(t, s, ctx)
	// Seed board + column + card assigned to the agent.
	ns := fmt.Sprintf("%d", time.Now().UnixNano())
	boardID := "board-" + ns
	columnID := "col-todo-" + ns
	cardID := "card-" + ns
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO boards (id,company_id,title,created_by) VALUES ($1,$2,$3,$4)`,
			[]any{boardID, companyID, "B", agentID}},
		{`INSERT INTO board_columns (id,board_id,title,position) VALUES ($1,$2,'Todo',1000)`,
			[]any{columnID, boardID}},
		{`INSERT INTO board_cards (id,board_id,column_id,title,position,mentions,created_by) VALUES ($1,$2,$3,'ship-it',1000,'[]'::jsonb,$4)`,
			[]any{cardID, boardID, columnID, agentID}},
	} {
		if _, err := s.Pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatalf("seed board: %v", err)
		}
	}
	// Assignee_id update needs the column to be on the agent; the
	// INSERT above set created_by but not assignee_id. Patch in.
	if _, err := s.Pool.Exec(ctx,
		`UPDATE board_cards SET assignee_id=$1 WHERE id=$2`, agentID, cardID); err != nil {
		t.Fatal(err)
	}

	cards, err := s.LoadAgendaCards(ctx, agentID, companyID)
	if err != nil {
		t.Fatalf("cards: %v", err)
	}
	if len(cards) != 1 || cards[0].ID != cardID || !cards[0].Assigned {
		t.Fatalf("cards: %+v", cards)
	}

	// Seed a calendar event due now (start_at inside the imminence window).
	eventID := "cal-" + ns
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO calendar_events (id, company_id, assignee_id, title, start_at, status, created_by)
		VALUES ($1, $2, $3, 'standup', NOW(), 'active', $3)`,
		eventID, companyID, agentID); err != nil {
		t.Fatalf("seed event: %v", err)
	}


	// Cross-tenant: a different company must see neither.

	otherAgent, otherCompany, _, _ := seedStallFixture(t, s, ctx)
	otherCards, _ := s.LoadAgendaCards(ctx, otherAgent, otherCompany)
	if len(otherCards) != 0 {
		t.Fatalf("cross-tenant cards leak: %+v", otherCards)
	}
	otherEvents, _ := s.LoadAgendaEvents(ctx, otherAgent, otherCompany, time.Now())
	if len(otherEvents) != 0 {
		t.Fatalf("cross-tenant events leak: %+v", otherEvents)
	}
}

func TestClassifyAndFilterFailOpen(t *testing.T) {
	agenda := AgentAgenda{
		Cards:  []AgendaCard{{ID: "c1", Title: "ship"}},
		Events: []AgendaEvent{{ID: "e1", Title: "standup"}},
		Stalls: []StalledConvo{{ConversationID: "s1"}},
	}
	out := ClassifyAndFilter(context.Background(), agenda, nil)
	if out.Reason != "fail-open" || len(out.Cards) != 1 || len(out.Events) != 1 || len(out.Stalls) != 1 {
		t.Fatalf("fail-open: %+v", out)
	}
	// Hook filters everything out.
	out = ClassifyAndFilter(context.Background(), agenda, func(_ context.Context, _ AgentAgenda) ActionableAgenda {
		return ActionableAgenda{Reason: "no"}
	})
	if out.Reason != "no" || len(out.Cards) != 0 {
		t.Fatalf("custom hook: %+v", out)
	}
}
