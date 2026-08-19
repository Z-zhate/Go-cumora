package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// seedInboxFixture: agent's conversation with unread peer messages
// (including a quote + attachment) plus a read conversation.
func seedInboxFixture(t *testing.T, s *Store, ctx context.Context) (agentID, convoID string) {
	t.Helper()
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID := "c-" + ns
	agentID, humanID := "agent-"+ns, "human-"+ns
	convoID = "convo-" + ns

	seeds := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO companies (id,name,slug) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, []any{companyID, "Poc", companyID}},
		{`INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status) VALUES
		  ($1,$2,'agent','Agent One','A','#f00','avail'),($3,$2,'human','Human One','H','#00f','avail')
		  ON CONFLICT DO NOTHING`, []any{agentID, companyID, humanID}},
		{`INSERT INTO conversations (id,kind,title,topic,members,company_id) VALUES
		  ($1,'group','Launch Thread','ship the thing',$2::jsonb,$3)`,
			[]any{convoID, fmt.Sprintf(`["%s","%s"]`, humanID, agentID), companyID}},
		{`INSERT INTO conversation_counters (conversation_id,next_sequence) VALUES ($1,4)`, []any{convoID}},
		{`INSERT INTO messages (id,conversation_id,author_id,kind,body,sequence,attachment,created_at,company_id) VALUES
		  ($1,$2,$3,'text','original thought',1,NULL,NOW()-INTERVAL '3 minutes',$4),
		  ($5,$2,$6,'text','check this out',2,$7::jsonb,NOW()-INTERVAL '2 minutes',$4),
		  ($8,$2,$9,'text','quoting you',3,$10,NOW(),$4)`,
			[]any{"m1-" + ns, convoID, humanID, companyID,
				"m2-" + ns, humanID, fmt.Sprintf(`{"kind":"img","name":"shot.png","url":"https://x/s.png","size":1234}`),
				"m3-" + ns, humanID, "null"}},
	}
	for _, s2 := range seeds {
		if _, err := s.Pool.Exec(ctx, s2.q, s2.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	// Quoted message: make m3 quote m1.
	if _, err := s.Pool.Exec(ctx,
		`UPDATE messages SET quoted_message_id = $1 WHERE body = 'quoting you'`,
		"m1-"+ns); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM conversations WHERE company_id=$1`,
			`DELETE FROM participants WHERE company_id=$1`,
			`DELETE FROM companies WHERE id=$1`,
		} {
			_, _ = s.Pool.Exec(ctx, q, companyID)
		}
	})
	return agentID, convoID
}

func TestInboxText(t *testing.T) {
	s, _, ctx := testStack(t)
	agentID, convoID := seedInboxFixture(t, s, ctx)

	out, err := Inbox(ctx, s, agentID, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "3 unread message(s) for "+agentID) {
		t.Fatalf("header: %q", out)
	}
	if !strings.Contains(out, `# `+convoID+`  [group]  "Launch Thread"`) {
		t.Fatalf("convo header: %q", out)
	}
	if !strings.Contains(out, "Topic: ship the thing") {
		t.Fatalf("topic: %q", out)
	}
	if !strings.Contains(out, "Human One: check this out") {
		t.Fatalf("message body: %q", out)
	}
	if !strings.Contains(out, "↳ [img] shot.png 1234B → https://x/s.png") {
		t.Fatalf("attachment: %q", out)
	}
	if !strings.Contains(out, "↩ quoting [m1-") || !strings.Contains(out, "original thought") {
		t.Fatalf("quote inline: %q", out)
	}
	if !strings.Contains(out, "cumora ack <convo_id>") {
		t.Fatalf("footer: %q", out)
	}
}

func TestInboxJSONAndFilter(t *testing.T) {
	s, _, ctx := testStack(t)
	agentID, convoID := seedInboxFixture(t, s, ctx)

	out, err := Inbox(ctx, s, agentID, convoID, true)
	if err != nil {
		t.Fatal(err)
	}
	var rows []InboxRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("json: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("expected 3 rows, got %d", len(rows))
	}
	if rows[2].Quoted == nil || rows[2].Quoted.AuthorName != "Human One" {
		t.Fatalf("quoted summary missing: %+v", rows[2])
	}

	// Filter to a nonexistent convo → empty.
	out, err = Inbox(ctx, s, agentID, "convo-nonexistent", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "inbox empty") {
		t.Fatalf("empty filter: %q", out)
	}
}

