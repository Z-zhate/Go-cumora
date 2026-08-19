package agent

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
)

type mentionSink struct {
	mu    sync.Mutex
	wakes []string
}

func (m *mentionSink) Wake(_ context.Context, agentID, reason, convoID string, _ *SteerWakePayload, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.wakes = append(m.wakes, agentID+":"+reason)
	return nil
}

func TestCardLifecycle(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, companyID := seedMemoryFixture(t, s, ctx)
	sink := &mentionSink{}

	// Board + column.
	boardID, err := s.BoardCreate(ctx, r, agentID, companyID, "Board A", "")
	if err != nil {
		t.Fatal(err)
	}
	detail, err := s.BoardShow(ctx, companyID, boardID)
	if err != nil {
		t.Fatal(err)
	}
	colID := detail.Columns[0].ID

	// Add a card mentioning another agent.
	cardID, err := s.CardAdd(ctx, r, sink, agentID, companyID, boardID,
		"ship the thing", colID, "do it soon", "agent-b-"+shortID())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(cardID, "card-") {
		t.Fatalf("card id: %q", cardID)
	}
	// Mentions extracted + woken.
	if len(sink.wakes) == 0 {
		t.Fatalf("mention wake missing: %v", sink.wakes)
	}
	// Second card position appends.
	cardID2, err := s.CardAdd(ctx, r, sink, agentID, companyID, boardID, "another", colID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	var pos1, pos2 int
	_ = s.Pool.QueryRow(ctx, `SELECT position FROM board_cards WHERE id=$1`, cardID).Scan(&pos1)
	_ = s.Pool.QueryRow(ctx, `SELECT position FROM board_cards WHERE id=$1`, cardID2).Scan(&pos2)
	if pos2-pos1 != 1000 {
		t.Fatalf("position append: %d -> %d", pos1, pos2)
	}

	// ls + show.
	out, err := Card(ctx, s, r, nil, agentID, companyID, "ls", boardID, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "ship the thing") {
		t.Fatalf("ls: %q", out)
	}
	out, err = Card(ctx, s, r, nil, agentID, companyID, "show", cardID, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "# ship the thing") || !strings.Contains(out, "board:    "+boardID) {
		t.Fatalf("show: %q", out)
	}
	// JSON.
	out, err = Card(ctx, s, r, nil, agentID, companyID, "show", cardID, "", true)
	if err != nil {
		t.Fatal(err)
	}
	var parsed CardDetail
	if err := json.Unmarshal([]byte(out), &parsed); err != nil || parsed.ID != cardID {
		t.Fatalf("json: %v %+v", err, parsed)
	}

	// Claim assigns to me.
	claimed, err := s.CardClaim(ctx, companyID, cardID, agentID)
	if err != nil || claimed != cardID {
		t.Fatalf("claim: %v %v", claimed, err)
	}
	var assignee *string
	_ = s.Pool.QueryRow(ctx, `SELECT assignee_id FROM board_cards WHERE id=$1`, cardID).Scan(&assignee)
	if assignee == nil || *assignee != agentID {
		t.Fatalf("assignee after claim: %v", assignee)
	}

	// Cross-tenant isolation.
	otherID, _ := seedMemoryFixture(t, s, ctx)
	if _, err := Card(ctx, s, r, nil, agentID, otherID, "show", cardID, "", false); err == nil {
		t.Fatal("cross-tenant show must fail")
	}
}
