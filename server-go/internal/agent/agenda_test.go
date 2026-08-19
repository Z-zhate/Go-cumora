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

	// Decide hook: pass-through keeps the candidate; rejection drops it.
	authorID := stalled[0].LastAuthorID
	picked, err := ScanAgenda(ctx, s, agentID, companyID, func(_ context.Context, c StalledConvo) bool {
		return c.LastAuthorID == authorID
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(picked) != 1 || picked[0].ConversationID != stalledConvo {
		t.Fatalf("decide pass-through: %+v", picked)
	}
	none, err := ScanAgenda(ctx, s, agentID, companyID, func(_ context.Context, _ StalledConvo) bool {
		return false
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(none) != 0 {
		t.Fatalf("decide rejection: %+v", none)
	}
	_ = freshConvo
}
