package agent

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// TestWakeSkipsDepartedAgent pins the off-boarding filter in wake routing:
// an agent that has departed_at set must not be selected as a wake
// recipient even while its id is still listed in conversations.members
// (and therefore in the trigger-maintained conversation_members
// projection). Clearing departed_at restores delivery, proving the filter
// keys off the roster state rather than skipping the participant always.
func TestWakeSkipsDepartedAgent(t *testing.T) {
	s, r, ctx := testStack(t)
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID := "c-" + ns
	departed, live := "agent-departed-"+ns, "agent-live-"+ns
	human := "human-" + ns
	convoID := "convo-" + ns

	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO companies (id,name,slug) VALUES ($1,'Poc',$1) ON CONFLICT DO NOTHING`, companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status,departed_at) VALUES
		  ($1,$2,'agent','Departed','D','#f00','resting',NOW()),
		  ($3,$2,'agent','Live','L','#0f0','avail',NULL),
		  ($4,$2,'human','H','H','#00f','avail',NULL) ON CONFLICT DO NOTHING`,
		departed, companyID, live, human); err != nil {
		t.Fatal(err)
	}
	// The departed agent stays in the member list on purpose.
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO conversations (id,kind,title,members,company_id) VALUES ($1,'group','poc',$2::jsonb,$3)`,
		convoID, fmt.Sprintf(`["%s","%s","%s"]`, departed, live, human), companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO conversation_counters (conversation_id,next_sequence) VALUES ($1,2)`, convoID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM conversation_mutes WHERE conversation_id=$1`,
			`DELETE FROM conversations WHERE company_id=$1`,
			`DELETE FROM participants WHERE company_id=$1`,
			`DELETE FROM companies WHERE id=$1`,
		} {
			_, _ = s.Pool.Exec(ctx, q, companyID)
		}
	})

	// The members projection must actually contain the departed id, else
	// this test would pass vacuously.
	var projected int
	if err := s.Pool.QueryRow(ctx,
		`SELECT count(*) FROM conversation_members WHERE conversation_id=$1 AND participant_id=$2`,
		convoID, departed).Scan(&projected); err != nil {
		t.Fatal(err)
	}
	if projected == 0 {
		t.Fatal("precondition: departed agent missing from conversation_members projection")
	}

	sink := &fakeSink{}
	sch := &Scheduler{Redis: r, Store: s, Sink: sink, FanoutConcurrency: 4, Ready: make(chan struct{})}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { _ = sch.Run(runCtx) }()
	<-sch.Ready

	// Departed agent is in members but off the roster: skipped.
	publishMessageNew(t, r, ctx, "", convoID, "msg-"+ns+"-a", human, "hello team")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !sink.contains(live) {
		time.Sleep(50 * time.Millisecond)
	}
	if !sink.contains(live) {
		t.Fatalf("live agent should have been woken: %v", sink.wakes)
	}
	if sink.contains(departed) {
		t.Fatalf("departed agent must not be woken: %v", sink.wakes)
	}

	// Same agent, back on the roster: now woken (filter is departed_at,
	// not a blanket skip).
	if _, err := s.Pool.Exec(ctx,
		`UPDATE participants SET departed_at = NULL WHERE id = $1 AND company_id = $2`,
		departed, companyID); err != nil {
		t.Fatal(err)
	}
	publishMessageNew(t, r, ctx, "", convoID, "msg-"+ns+"-b", human, "hello again")
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !sink.contains(departed) {
		time.Sleep(50 * time.Millisecond)
	}
	if !sink.contains(departed) {
		t.Fatalf("reactivated agent must be woken: %v", sink.wakes)
	}
}
