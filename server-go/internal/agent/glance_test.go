package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// seedGlanceFixture: convo with human + agent messages incl. tool/system.
func seedGlanceFixture(t *testing.T, s *Store, ctx context.Context) (agentID, humanID, convoID string) {
	t.Helper()
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID := "c-" + ns
	agentID, humanID = "agent-"+ns, "human-"+ns
	convoID = "convo-" + ns

	seeds := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO companies (id,name,slug) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, []any{companyID, "Poc", companyID}},
		{`INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status) VALUES
		  ($1,$2,'agent','Agent One','A','#f00','avail'),($3,$2,'human','Human One','H','#00f','avail')
		  ON CONFLICT DO NOTHING`, []any{agentID, companyID, humanID}},
		{`INSERT INTO conversations (id,kind,title,members,company_id) VALUES ($1,'group','poc',$2::jsonb,$3)`,
			[]any{convoID, fmt.Sprintf(`["%s","%s"]`, humanID, agentID), companyID}},
		{`INSERT INTO conversation_counters (conversation_id,next_sequence) VALUES ($1,4)`, []any{convoID}},
		{`INSERT INTO messages (id,conversation_id,author_id,kind,body,sequence,created_at,company_id) VALUES
		  ($1,$2,$3,'text','first hello',1,NOW()-INTERVAL '2 minutes',$4),
		  ($5,$2,$6,'tool','{"tool":"bash"}',2,NOW()-INTERVAL '1 minute',$4),
		  ($7,$2,$8,'system','quota notice',3,NOW(),$4)`,
			[]any{"m1-" + ns, convoID, humanID, companyID, "m2-" + ns, agentID, "m3-" + ns, "system"}},
	}
	for _, s2 := range seeds {
		if _, err := s.Pool.Exec(ctx, s2.q, s2.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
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
	return agentID, humanID, convoID
}

func TestGlanceText(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, _, convoID := seedGlanceFixture(t, s, ctx)

	out, err := Glance(ctx, s, r, agentID, convoID, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Glance into "+convoID+" — last 3 message(s):") {
		t.Fatalf("header missing: %q", out)
	}
	if !strings.Contains(out, "Agent One") || !strings.Contains(out, "Human One") {
		t.Fatalf("author names missing: %q", out)
	}
	if !strings.Contains(out, "▸ME") {
		t.Fatalf("own-message marker missing: %q", out)
	}
	if !strings.Contains(out, "[tool call]") || !strings.Contains(out, "[system]") {
		t.Fatalf("kind markers missing: %q", out)
	}

	// Seen cursor advanced to the newest shown sequence (3).
	if got := r.GetSeen(ctx, agentID, convoID); got != 3 {
		t.Fatalf("seen = %d, want 3", got)
	}
}

func TestGlanceJSON(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, _, convoID := seedGlanceFixture(t, s, ctx)

	out, err := Glance(ctx, s, r, agentID, convoID, true)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		ConversationID string      `json:"conversation_id"`
		Recent         []GlanceRow `json:"recent"`
	}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if parsed.ConversationID != convoID || len(parsed.Recent) != 3 {
		t.Fatalf("json shape wrong: %+v", parsed)
	}
	if parsed.Recent[0].Kind != "text" || parsed.Recent[1].Kind != "tool" || parsed.Recent[2].Kind != "system" {
		t.Fatalf("order wrong: %+v", parsed.Recent)
	}
	if got := r.GetSeen(ctx, agentID, convoID); got != 3 {
		t.Fatalf("seen = %d, want 3", got)
	}
}

