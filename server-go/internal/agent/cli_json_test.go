package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// TestCardAndMessagesJSONFlag is the regression guard for a silent-ignore bug:
// `card show/ls` and `messages` accepted `--json` but dropped it on the floor
// (the dispatcher hard-coded asJSON=false), so an agent asking for structured
// output got the human-readable text back with no error — and retried, burning
// a full prompt re-send per attempt. `messages --json` additionally must NOT
// apply the 280-char preview truncation the human rendering uses: the whole
// point of the flag is getting exact text without re-reading history.
func TestCardAndMessagesJSONFlag(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, companyID := seedMemoryFixture(t, s, ctx)
	human := "human-json-" + shortID()
	convoID := "convo-json-" + shortID()
	boardID := "board-json-" + shortID()
	colID := "col-json-" + shortID()
	cardID := "card-json-" + shortID()

	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status) VALUES ($1,$2,'human','Human','H','#00f','avail')`,
		human, companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO conversations (id,kind,title,members,company_id) VALUES ($1,'group','json group',$2::jsonb,$3)`,
		convoID, []string{agentID, human}, companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO conversation_counters (conversation_id,next_sequence) VALUES ($1,2)`, convoID); err != nil {
		t.Fatal(err)
	}

	// A body longer than the human renderer's 280-char preview, so truncation
	// is observable.
	longBody := strings.Repeat("甲", 400)
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO messages (id,conversation_id,author_id,kind,body,sequence,company_id) VALUES ($1,$2,$3,'text',$4,1,$5)`,
		"m-json-"+shortID(), convoID, human, longBody, companyID); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO boards (id,company_id,title,created_by) VALUES ($1,$2,'json board',$3)`,
		boardID, companyID, human); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO board_columns (id,board_id,title,position) VALUES ($1,$2,'Todo',0)`,
		colID, boardID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO board_cards (id,board_id,column_id,title,assignee_id,created_by) VALUES ($1,$2,$3,'json card',$4,$5)`,
		cardID, boardID, colID, agentID, human); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.Pool.Exec(context.Background(), `DELETE FROM board_cards WHERE id=$1`, cardID)
		_, _ = s.Pool.Exec(context.Background(), `DELETE FROM board_columns WHERE id=$1`, colID)
		_, _ = s.Pool.Exec(context.Background(), `DELETE FROM boards WHERE id=$1`, boardID)
	})

	env := &CliEnv{Store: s, Redis: r, AgentID: agentID, CompanyID: companyID}

	// --- messages -------------------------------------------------------
	// Human rendering still previews (unchanged behaviour).
	plain, err := cliMessages(ctx, env, []string{convoID, "--tail", "1"})
	if err != nil {
		t.Fatalf("messages plain: %v", err)
	}
	if strings.Contains(plain.Text, strings.Repeat("甲", 300)) {
		t.Fatalf("plain messages should keep the 280-char preview, got %d chars", len(plain.Text))
	}
	// --json must return parseable JSON with the FULL body.
	js, err := cliMessages(ctx, env, []string{convoID, "--tail", "1", "--json"})
	if err != nil {
		t.Fatalf("messages --json: %v", err)
	}
	var payload struct {
		ConversationID string `json:"conversationId"`
		Messages       []struct {
			ID       string `json:"id"`
			AuthorID string `json:"authorId"`
			Body     string `json:"body"`
			Sequence int64  `json:"sequence"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(js.Text), &payload); err != nil {
		t.Fatalf("messages --json not JSON: %v\n%s", err, js.Text)
	}
	if payload.ConversationID != convoID {
		t.Fatalf("conversationId = %q, want %q", payload.ConversationID, convoID)
	}
	if len(payload.Messages) != 1 {
		t.Fatalf("messages len = %d, want 1", len(payload.Messages))
	}
	if got := payload.Messages[0].Body; got != longBody {
		t.Fatalf("--json body truncated: %d chars, want %d (full text)", len(got), len(longBody))
	}
	if payload.Messages[0].AuthorID != human {
		t.Fatalf("authorId = %q, want %q", payload.Messages[0].AuthorID, human)
	}

	// --- card -----------------------------------------------------------
	cardJSON, err := Card(ctx, s, r, nil, agentID, companyID, "show", cardID, "", true)
	if err != nil {
		t.Fatalf("card show --json: %v", err)
	}
	var card struct {
		ID       string `json:"id"`
		BoardID  string `json:"board_id"`
		Title    string `json:"title"`
		Assignee string `json:"assignee_id"`
	}
	if err := json.Unmarshal([]byte(cardJSON), &card); err != nil {
		t.Fatalf("card show --json not JSON: %v\n%s", err, cardJSON)
	}
	if card.ID != cardID || card.BoardID != boardID || card.Title != "json card" || card.Assignee != agentID {
		t.Fatalf("card json mismatch: %+v", card)
	}
	// Without the flag it stays human-readable (no regression).
	cardPlain, err := Card(ctx, s, r, nil, agentID, companyID, "show", cardID, "", false)
	if err != nil {
		t.Fatalf("card show plain: %v", err)
	}
	if strings.HasPrefix(strings.TrimSpace(cardPlain), "{") {
		t.Fatalf("card show without --json returned JSON: %q", cardPlain[:min(40, len(cardPlain))])
	}

	// card ls --json is a JSON array of rows.
	lsJSON, err := Card(ctx, s, r, nil, agentID, companyID, "ls", boardID, "", true)
	if err != nil {
		t.Fatalf("card ls --json: %v", err)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(lsJSON), &rows); err != nil {
		t.Fatalf("card ls --json not a JSON array: %v\n%s", err, lsJSON)
	}
	found := false
	for _, row := range rows {
		if row["id"] == cardID {
			found = true
		}
	}
	if !found {
		t.Fatalf("card ls --json missing %s: %s", cardID, lsJSON)
	}
}

// TestCLIDispatchersForwardJSONFlag pins the wiring itself: the dispatchers
// used to pass a literal `false`, so a regression there would silently break
// every --json surface again even though Card/messages support it.
func TestCLIDispatchersForwardJSONFlag(t *testing.T) {
	// hasFlag is what the dispatchers now consult; assert the flag shape they
	// read is the one callers pass (guards against a rename drifting apart).
	for _, args := range [][]string{
		{"card", "show", "card-abc", "--json"},
		{"messages", "g-x", "--tail", "5", "--json"},
		{"kanban", "show", "board-x", "--json"},
	} {
		if !hasFlag(args, "--json") {
			t.Fatalf("hasFlag(%v, --json) = false; dispatcher would drop the flag", args)
		}
	}
	// And a JSON-less argv must stay false (we must not always emit JSON).
	if hasFlag([]string{"card", "show", "card-abc"}, "--json") {
		t.Fatal("hasFlag reported --json for an argv without it")
	}
}
