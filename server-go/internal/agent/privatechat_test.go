package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// seedDMFixture: two agents + a human in one company.
func seedDMFixture(t *testing.T, s *Store, ctx context.Context) (agentA, agentB, humanID, companyID string) {
	t.Helper()
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID = "c-" + ns
	agentA, agentB, humanID = "agent-a-"+ns, "agent-b-"+ns, "human-"+ns
	seeds := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO companies (id,name,slug) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, []any{companyID, "Poc", companyID}},
		{`INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status) VALUES
		  ($1,$2,'agent','Agent A','A','#f00','avail'),
		  ($3,$2,'agent','Agent B','B','#0f0','avail'),
		  ($4,$2,'human','Human H','H','#00f','avail')
		  ON CONFLICT DO NOTHING`, []any{agentA, companyID, agentB, humanID}},
	}
	for _, s2 := range seeds {
		if _, err := s.Pool.Exec(ctx, s2.q, s2.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM conversation_reads WHERE user_id IN ($1,$2,$3)`,
			`DELETE FROM conversations WHERE company_id=$1`,
			`DELETE FROM participants WHERE company_id=$1`,
			`DELETE FROM companies WHERE id=$1`,
		} {
			_, _ = s.Pool.Exec(ctx, q, agentA, agentB, humanID)
		}
	})
	return agentA, agentB, humanID, companyID
}

func TestDmOpenAndReuse(t *testing.T) {
	s, r, ctx := testStack(t)
	agentA, agentB, _, _ := seedDMFixture(t, s, ctx)

	// Open the DM.
	res, err := DM(ctx, s, r, agentA, agentB, "strategy", "psst, talk in private")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.ConversationID, "direct-") {
		t.Fatalf("convo id: %q", res.ConversationID)
	}
	// Message landed with sequence 1.
	var seq int64
	var body string
	if err := s.Pool.QueryRow(ctx,
		`SELECT sequence, body FROM messages WHERE conversation_id=$1 AND author_id=$2 ORDER BY sequence DESC LIMIT 1`,
		res.ConversationID, agentA).Scan(&seq, &body); err != nil {
		t.Fatal(err)
	}
	if seq != 1 || body != "psst, talk in private" {
		t.Fatalf("message: seq=%d body=%q", seq, body)
	}
	// Instigator auto-acked (conversation_reads row exists).
	var reads int
	if err := s.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM conversation_reads WHERE user_id=$1 AND conversation_id=$2`,
		agentA, res.ConversationID).Scan(&reads); err != nil {
		t.Fatal(err)
	}
	if reads != 1 {
		t.Fatalf("instigator ack missing: %d", reads)
	}

	// Second DM between the same pair REUSES the conversation.
	res2, err := DM(ctx, s, r, agentA, agentB, "more", "second message")
	if err != nil {
		t.Fatal(err)
	}
	if res2.ConversationID != res.ConversationID {
		t.Fatalf("DM must reuse the direct conversation: %s vs %s", res2.ConversationID, res.ConversationID)
	}
	// Order-independent: swapped pair finds the same conversation.
	res3, err := DM(ctx, s, r, agentB, agentA, "", "reply from B")
	if err != nil {
		t.Fatal(err)
	}
	if res3.ConversationID != res.ConversationID {
		t.Fatalf("swapped pair must reuse: %s", res3.ConversationID)
	}
	// Sequences stayed monotonic in the shared conversation.
	var maxSeq int64
	if err := s.Pool.QueryRow(ctx,
		`SELECT MAX(sequence) FROM messages WHERE conversation_id=$1`, res.ConversationID).Scan(&maxSeq); err != nil {
		t.Fatal(err)
	}
	if maxSeq != 3 {
		t.Fatalf("max seq = %d, want 3", maxSeq)
	}
}

func TestDmValidation(t *testing.T) {
	s, r, ctx := testStack(t)
	agentA, _, humanID, _ := seedDMFixture(t, s, ctx)

	// Self-DM rejected.
	if _, err := DM(ctx, s, r, agentA, agentA, "x", "y"); err == nil {
		t.Fatal("self-DM must fail")
	}
	// Unknown partner rejected.
	if _, err := DM(ctx, s, r, agentA, "ghost-agent", "x", "y"); err == nil {
		t.Fatal("unknown partner must fail")
	}
	// Agent → human DM is allowed (partner validated by existence).
	res, err := DM(ctx, s, r, agentA, humanID, "host note", "quiet word to the host")
	if err != nil {
		t.Fatalf("agent→human DM: %v", err)
	}
	if !strings.HasPrefix(res.ConversationID, "direct-") {
		t.Fatalf("convo id: %q", res.ConversationID)
	}
}

// TestDmOpenConcurrentRace: N concurrent FindOrCreateDirect calls for
// the same pair must reuse one conversation — the advisory lock
// serializes check-then-insert (regression: duplicate "Atlas ↔ Nova"
// DMs minted within the same millisecond).
func TestDmOpenConcurrentRace(t *testing.T) {
	s, _, ctx := testStack(t)
	agentA, agentB, _, companyID := seedDMFixture(t, s, ctx)

	const n = 8
	ids := make(chan string, n)
	errs := make(chan error, n)
	for range n {
		go func() {
			id, err := s.FindOrCreateDirect(ctx, agentA, agentB, companyID, "")
			ids <- id
			errs <- err
		}()
	}
	seen := map[string]bool{}
	for range n {
		if err := <-errs; err != nil {
			t.Fatalf("find-or-create: %v", err)
		}
		seen[<-ids] = true
	}
	if len(seen) != 1 {
		t.Fatalf("concurrent DM opens produced %d distinct conversations", len(seen))
	}
	var count int
	if err := s.Pool.QueryRow(ctx,
		`SELECT count(*) FROM conversations WHERE company_id=$1 AND kind='direct'
		  AND members @> to_jsonb(ARRAY[$2::text]) AND members @> to_jsonb(ARRAY[$3::text])`,
		companyID, agentA, agentB).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("direct convo count = %d, want 1", count)
	}
}
