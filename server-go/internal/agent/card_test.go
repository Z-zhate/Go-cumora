package agent

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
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
	claimed, err := s.CardClaim(ctx, r, agentID, companyID, cardID)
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

func TestCardMoveAssignRenameCommentDelete(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, companyID := seedMemoryFixture(t, s, ctx)
	sink := &mentionSink{}

	boardID, err := s.BoardCreate(ctx, r, agentID, companyID, "Ops", "")
	if err != nil {
		t.Fatal(err)
	}
	detail, _ := s.BoardShow(ctx, companyID, boardID)
	if len(detail.Columns) < 3 {
		t.Fatal("seeded columns missing")
	}
	todo, doing := detail.Columns[0].ID, detail.Columns[1].ID
	cardID, err := s.CardAdd(ctx, r, sink, agentID, companyID, boardID, "ship", todo, "", "")
	if err != nil {
		t.Fatal(err)
	}
	// move.
	if err := s.CardMove(ctx, r, agentID, companyID, cardID, doing); err != nil {
		t.Fatalf("move: %v", err)
	}

	// assign to someone.
	other := "agent-x-" + shortID()
	if err := s.CardAssign(ctx, r, agentID, companyID, cardID, other); err != nil {
		t.Fatalf("assign: %v", err)
	}
	var asg *string
	_ = s.Pool.QueryRow(ctx, `SELECT assignee_id FROM board_cards WHERE id=$1`, cardID).Scan(&asg)
	if asg == nil || *asg != other {
		t.Fatalf("assignee after assign: %v", asg)
	}

	// assign to null clears.
	if err := s.CardAssign(ctx, r, agentID, companyID, cardID, "null"); err != nil {
		t.Fatalf("assign null: %v", err)
	}
	asg = nil
	_ = s.Pool.QueryRow(ctx, `SELECT assignee_id FROM board_cards WHERE id=$1`, cardID).Scan(&asg)
	if asg != nil {
		t.Fatalf("assignee still: %v", asg)
	}

	// rename.
	if err := s.CardRename(ctx, r, agentID, companyID, cardID, "renamed title", nil); err != nil {
		t.Fatalf("rename: %v", err)
	}

	// comment + delete-comment round-trip.
	commentID, err := s.CardComment(ctx, r, sink, agentID, companyID, cardID, "first take @iris")
	if err != nil {
		t.Fatalf("comment: %v", err)
	}
	if err := s.CardDeleteComment(ctx, r, companyID, cardID, commentID, agentID); err != nil {
		t.Fatalf("delete-comment: %v", err)
	}

	// delete card.
	if err := s.CardDelete(ctx, r, agentID, companyID, cardID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := s.CardDelete(ctx, r, agentID, companyID, cardID); err == nil {
		t.Fatal("second delete should fail")
	}

	// Cross-tenant delete must fail.
	otherCompanyID, _ := seedMemoryFixture(t, s, ctx)
	if err := s.CardDelete(ctx, r, agentID, otherCompanyID, cardID); err == nil {
		t.Fatal("cross-tenant delete must fail")
	}
}

func TestCardOpsPublishBoardChanged(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, companyID := seedMemoryFixture(t, s, ctx)
	sink := &mentionSink{}

	boardID, err := s.BoardCreate(ctx, r, agentID, companyID, "Events", "")
	if err != nil {
		t.Fatal(err)
	}
	detail, _ := s.BoardShow(ctx, companyID, boardID)
	todo, doing := detail.Columns[0].ID, detail.Columns[1].ID
	cardID, err := s.CardAdd(ctx, r, sink, agentID, companyID, boardID, "evt", todo, "", "")
	if err != nil {
		t.Fatal(err)
	}

	sub := r.Subscribe(ctx, "cgpool:boards")
	defer sub.Close()
	// Drain stale events (BoardCreate + CardAdd) so only op events remain.
	drain := func() {
		for {
			select {
			case <-sub.Channel():
			default:
				return
			}
		}
	}
	drain()

	want := map[string]string{}
	if err := s.CardMove(ctx, r, agentID, companyID, cardID, doing); err != nil {
		t.Fatal(err)
	}
	want["card.moved"] = cardID
	other := "agent-x-" + shortID()
	if err := s.CardAssign(ctx, r, agentID, companyID, cardID, other); err != nil {
		t.Fatal(err)
	}
	want["card.updated"] = cardID
	if err := s.CardRename(ctx, r, agentID, companyID, cardID, "evt2", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CardComment(ctx, r, sink, agentID, companyID, cardID, "note"); err != nil {
		t.Fatal(err)
	}
	want["card.comment.created"] = cardID

	seen := map[string]string{}
	timeout := time.After(5 * time.Second)
	for len(seen) < len(want) {
		select {
		case msg := <-sub.Channel():
			var ev map[string]any
			if err := json.Unmarshal([]byte(msg.Payload), &ev); err != nil {
				continue
			}
			if ev["type"] != "board.changed" {
				t.Fatalf("event type must be board.changed, got %v (%s)", ev["type"], msg.Payload)
			}
			kind, _ := ev["kind"].(string)
			cid, _ := ev["cardId"].(string)
			bid, _ := ev["boardId"].(string)
			if bid != boardID {
				t.Fatalf("event boardId = %q, want %q", bid, boardID)
			}
			seen[kind] = cid
		case <-timeout:
			t.Fatalf("missing board.changed events: want %v, seen %v", want, seen)
		}
	}
	for kind, cid := range want {
		if seen[kind] != cid {
			t.Fatalf("kind %s: cardId = %q, want %q", kind, seen[kind], cid)
		}
	}
}

func TestCardCLIRoundTrip(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, companyID := seedMemoryFixture(t, s, ctx)
	sink := &mentionSink{}
	boardID, err := s.BoardCreate(ctx, r, agentID, companyID, "B", "")
	if err != nil {
		t.Fatal(err)
	}
	detail, _ := s.BoardShow(ctx, companyID, boardID)
	todo, doing := detail.Columns[0].ID, detail.Columns[1].ID

	env := &CliEnv{Store: s, Redis: r, Sink: sink, AgentID: agentID, CompanyID: companyID}
	cliArgs := []string{"add", boardID, "ship-the-thing", "--column", todo}
	if res, err := cliCardAdd(ctx, env, cliArgs); err != nil || res.ExitCode != 0 {
		t.Fatalf("card add CLI: %v %+v", err, res)
	}
	out, err := Card(ctx, s, r, nil, agentID, companyID, "ls", boardID, "", false)
	if err != nil || !strings.Contains(out, "ship-the-thing") {
		t.Fatalf("ls: %v %q", err, out)
	}

	var cardID string
	if err := s.Pool.QueryRow(ctx,
		`SELECT id FROM board_cards WHERE board_id=$1 ORDER BY position DESC LIMIT 1`, boardID).Scan(&cardID); err != nil {
		t.Fatalf("scan card id: %v", err)
	}
	if _, err := Card(ctx, s, r, nil, agentID, companyID, "move", cardID, doing, false); err != nil {
		t.Fatalf("move CLI: %v", err)
	}
	// rename via Card().
	if _, err := Card(ctx, s, r, nil, agentID, companyID, "rename", cardID, "Ship the thing!", false); err != nil {
		t.Fatalf("rename CLI: %v", err)
	}
	// assign via Card().
	if _, err := Card(ctx, s, r, nil, agentID, companyID, "assign", cardID, "agent-x", false); err != nil {
		t.Fatalf("assign CLI: %v", err)
	}
	// comment via Card().
	if _, err := Card(ctx, s, r, sink, agentID, companyID, "comment", cardID, "looks good", false); err != nil {
		t.Fatalf("comment CLI: %v", err)
	}
	// claim via Card().
	if _, err := Card(ctx, s, r, nil, agentID, companyID, "claim", cardID, "", false); err != nil {
		t.Fatalf("claim CLI: %v", err)
	}
	// delete via Card().
	if _, err := Card(ctx, s, r, nil, agentID, companyID, "delete", cardID, "", false); err != nil {
		t.Fatalf("delete CLI: %v", err)
	}
}
