package agent

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestConcurrentReplyZeroDuplicates is the counting-game acceptance
// equivalent (GO_MIGRATION §12: "并发双 Agent 抢答 0 重复落库"): N
// agents hammer Reply on the same 3+ member conversation with distinct
// bodies. The authoritative gate ③ (conversation_counters row lock +
// in-tx verbatim recheck) must serialize them — every message lands
// with a unique monotonic sequence, no duplicate bodies, no lost
// sequences.
func TestConcurrentReplyZeroDuplicates(t *testing.T) {
	pool, r, ctx := testPoolT(t)
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID, convoID := "c-"+ns, "cv-"+ns
	if _, err := pool.Exec(ctx, `INSERT INTO companies (id,name,slug) VALUES ($1,'p','p') ON CONFLICT DO NOTHING`, companyID); err != nil {
		t.Fatal(err)
	}
	// Participants BEFORE the conversation: the AFTER INSERT trigger on
	// conversations projects `members` into conversation_members, which has a
	// FK to participants(id, company_id). Inserting the conversation first
	// fails on that FK.
	for _, aid := range []string{"a-" + ns, "b-" + ns, "c-" + ns} {
		if _, err := pool.Exec(ctx, `
			INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
			 VALUES ($1,$2,'agent','A','A','#0af','resting')`, aid, companyID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO conversations (id,kind,title,members,company_id) VALUES ($1,'group','p',$2::jsonb,$3)`,
		convoID, fmt.Sprintf(`["a-%s","b-%s","c-%s"]`, ns, ns, ns), companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO conversation_counters (conversation_id,next_sequence) VALUES ($1,1)`, convoID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM messages WHERE conversation_id=$1`, convoID)
		_, _ = pool.Exec(ctx, `DELETE FROM conversation_counters WHERE conversation_id=$1`, convoID)
		_, _ = pool.Exec(ctx, `DELETE FROM conversations WHERE id=$1`, convoID)
		_, _ = pool.Exec(ctx, `DELETE FROM participants WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
	})

	store := &Store{Pool: pool}
	agents := []string{"a-" + ns, "b-" + ns, "c-" + ns}
	const perAgent = 20
	var wg sync.WaitGroup
	held := make(chan string, 100)
	for _, a := range agents {
		wg.Add(1)
		go func(agentID string) {
			defer wg.Done()
			for i := 0; i < perAgent; i++ {
				body := fmt.Sprintf("%s-%d", agentID, i)
				res, err := Reply(ctx, store, r, agentID, convoID, body, ReplyFlags{})
				if err != nil {
					t.Errorf("reply err for %s: %v", agentID, err)
					return
				}
				if res.ExitCode != 0 {
					held <- fmt.Sprintf("%s: %s", agentID, res.HeldReason)
				}
			}
		}(a)
	}
	wg.Wait()
	close(held)

	// Every message that landed must be distinct + sequences contiguous.
	rows, err := pool.Query(ctx, `
		SELECT body, sequence FROM messages
		 WHERE conversation_id=$1 AND kind='text' ORDER BY sequence`, convoID)
	if err != nil {
		t.Fatal(err)
	}
	type msg struct {
		body     string
		sequence int64
	}
	var msgs []msg
	seen := map[string]bool{}
	for rows.Next() {
		var m msg
		if err := rows.Scan(&m.body, &m.sequence); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		if seen[m.body] {
			t.Fatalf("duplicate body landed: %q", m.body)
		}
		seen[m.body] = true
		msgs = append(msgs, m)
	}
	rows.Close()
	if len(msgs) == 0 {
		t.Fatal("no messages landed")
	}
	// Sequences contiguous from 1.
	for i, m := range msgs {
		if m.sequence != int64(i+1) {
			t.Fatalf("sequence gap: msgs[%d] = %d, want %d", i, m.sequence, i+1)
		}
	}
	// Concurrent sends can legitimately trip gate ① after another agent
	// advances the room while this agent's seen cursor is stale. It is a
	// valid HELD outcome, not a duplicate or lost-message failure.
	heldCount := 0
	for h := range held {
		heldCount++
		if !strings.Contains(h, "verbatim duplicate") &&
			!strings.Contains(h, "you already posted") &&
			!strings.Contains(h, "you have not been shown newer messages") {
			t.Fatalf("unexpected held reason: %s", h)
		}
	}
	t.Logf("concurrent reply OK: %d landed (0 dup, contiguous seq), %d HELD",
		len(msgs), heldCount)
}
