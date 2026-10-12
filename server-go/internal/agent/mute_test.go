package agent

import (
	"fmt"
	"testing"
	"time"
)

// TestSchedulerMutePolicyParity pins the mute escape hatches
// (agent-mute.test.ts parity): a muted agent in a group is skipped for
// ordinary delivery but woken on an exact @mention or a quote reply
// targeting them; direct conversations are never muted.
func TestSchedulerMutePolicyParity(t *testing.T) {
	pool, _, ctx := testPoolT(t)
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID, convoID := "c-"+ns, "cv-"+ns
	agentA, agentB := "agent-a-"+ns, "agent-b-"+ns
	if _, err := pool.Exec(ctx, `INSERT INTO companies (id,name,slug) VALUES ($1,'p','p') ON CONFLICT DO NOTHING`, companyID); err != nil {
		t.Fatal(err)
	}
	// Participants BEFORE the conversation: the members projection trigger FKs
	// participants(id, company_id), so every listed member must already exist.
	human := "human-" + ns
	for _, a := range []string{agentA, agentB} {
		if _, err := pool.Exec(ctx, `
			INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
			 VALUES ($1,$2,'agent','A','A','#0af','resting')`, a, companyID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		 VALUES ($1,$2,'human','H','H','#00f','avail')`, human, companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO conversations (id,kind,title,members,company_id) VALUES ($1,'group','p',$2::jsonb,$3)`,
		convoID, fmt.Sprintf(`["%s","%s","%s"]`, agentA, agentB, human), companyID); err != nil {
		t.Fatal(err)
	}
	// agentB is muted (forever).
	if _, err := pool.Exec(ctx, `INSERT INTO conversation_mutes (conversation_id,user_id) VALUES ($1,$2)`, convoID, agentB); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM conversation_mutes WHERE conversation_id=$1`, convoID)
		_, _ = pool.Exec(ctx, `DELETE FROM conversations WHERE id=$1`, convoID)
		_, _ = pool.Exec(ctx, `DELETE FROM participants WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
	})

	// Plain message → muted agentB skipped, agentA woken.
	store := &Store{Pool: pool}
	ev, err := store.LoadConversationWakeInfo(ctx, convoID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ev.MutedAgentIDs) != 1 || ev.MutedAgentIDs[0] != agentB {
		t.Fatalf("muted set: %v", ev.MutedAgentIDs)
	}
	quoted := ""
	// Muted agentB is skipped for plain delivery.
	if shouldDeliverToMutedAgent(agentB, ev.Kind, "hello everyone", quoted) {
		t.Fatal("muted agentB must be skipped for plain delivery")
	}

	// Exact @mention → muted agentB woken.
	if !shouldDeliverToMutedAgent(agentB, ev.Kind, "hey @"+agentB+" what do you think", quoted) {
		t.Fatal("@mention must escape the mute")
	}
	// Partial-token guard: @agent-b2 must NOT match agent-b.
	if shouldDeliverToMutedAgent(agentB, ev.Kind, "hey @agent-b2-"+ns, quoted) {
		t.Fatal("partial id token must not escape mute")
	}
	// Quote reply targeting agentB → woken.
	if !shouldDeliverToMutedAgent(agentB, ev.Kind, "quoting you", agentB) {
		t.Fatal("quote reply must escape the mute")
	}
	// Direct conversation is never muted.
	if !shouldDeliverToMutedAgent(agentB, "direct", "anything", "") {
		t.Fatal("direct conversations cannot be muted")
	}
	t.Log("mute policy parity OK: skip/escape-hatch/direct")
}
