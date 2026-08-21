package agent

import (
	"strings"
	"testing"
)

func TestLowFrequencyCLICommands(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, companyID := seedMemoryFixture(t, s, ctx)
	human := "human-" + shortID()
	convoID := "convo-" + shortID()
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status) VALUES ($1,$2,'human','Human','H','#00f','avail')`,
		human, companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO conversations (id,kind,title,members,company_id) VALUES ($1,'group','poc group',$2::jsonb,$3)`,
		convoID, []string{agentID, human}, companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO conversation_counters (conversation_id,next_sequence) VALUES ($1,2)`, convoID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO messages (id,conversation_id,author_id,kind,body,sequence,company_id) VALUES ($1,$2,$3,'text','hello world',1,$4)`,
		"m-lf-"+shortID(), convoID, human, companyID); err != nil {
		t.Fatal(err)
	}

	env := &CliEnv{Store: s, Redis: r, AgentID: agentID, CompanyID: companyID}

	// participants.
	if res, err := cliParticipants(ctx, env, nil); err != nil || !strings.Contains(res.Text, agentID) {
		t.Fatalf("participants: %v %q", err, res.Text)
	}
	// conversations / groups / directs.
	if res, err := cliConversations(ctx, env, nil, ""); err != nil || !strings.Contains(res.Text, convoID) {
		t.Fatalf("conversations: %v %q", err, res.Text)
	}
	if res, err := cliConversations(ctx, env, nil, "group"); err != nil || !strings.Contains(res.Text, "poc group") {
		t.Fatalf("groups: %v %q", err, res.Text)
	}
	// members.
	if res, err := cliMembers(ctx, env, []string{convoID}); err != nil || !strings.Contains(res.Text, human) {
		t.Fatalf("members: %v %q", err, res.Text)
	}
	// messages (advances seen cursor).
	if res, err := cliMessages(ctx, env, []string{convoID}); err != nil || !strings.Contains(res.Text, "hello world") {
		t.Fatalf("messages: %v %q", err, res.Text)
	}
	if seq := r.GetSeen(ctx, agentID, convoID); seq != 1 {
		t.Fatalf("seen after messages = %d, want 1", seq)
	}
	// ack --all.
	if res, err := cliAck(ctx, env, []string{"ack", "--all"}); err != nil || !strings.Contains(res.Text, "acked") {
		t.Fatalf("ack: %v %q", err, res.Text)
	}
	// topic-set + topic.
	if res, err := cliTopicSet(ctx, env, []string{convoID, "shipping week"}); err != nil || !strings.Contains(res.Text, "topic set") {
		t.Fatalf("topic-set: %v %q", err, res.Text)
	}
	if res, err := cliTopicRead(ctx, env, []string{convoID}); err != nil || !strings.Contains(res.Text, "shipping week") {
		t.Fatalf("topic: %v %q", err, res.Text)
	}
	// rename.
	if res, err := cliRename(ctx, env, []string{convoID, "renamed group"}); err != nil || !strings.Contains(res.Text, "renamed") {
		t.Fatalf("rename: %v %q", err, res.Text)
	}
	// invite a fresh participant.
	fresh := "fresh-" + shortID()
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status) VALUES ($1,$2,'agent','Fresh','F','#0f0','avail')`,
		fresh, companyID); err != nil {
		t.Fatal(err)
	}
	if res, err := cliInvite(ctx, env, []string{convoID, fresh}); err != nil || !strings.Contains(res.Text, "invited") {
		t.Fatalf("invite: %v %q", err, res.Text)
	}
	// kick removes them again.
	if res, err := cliKick(ctx, env, []string{convoID, fresh}); err != nil || !strings.Contains(res.Text, "kicked") {
		t.Fatalf("kick: %v %q", err, res.Text)
	}
	// log note + list.
	if res, err := cliLog(ctx, env, []string{"note", "remember this"}); err != nil || !strings.Contains(res.Text, "logged") {
		t.Fatalf("log note: %v %q", err, res.Text)
	}
	if res, err := cliLog(ctx, env, []string{"log"}); err != nil || !strings.Contains(res.Text, "remember this") {
		t.Fatalf("log list: %v %q", err, res.Text)
	}
	// climate read (empty ok).
	if _, err := cliClimateRead(ctx, env, nil); err != nil {
		t.Fatalf("climate: %v", err)
	}
	// search hits the seeded message.
	if res, err := cliSearch(ctx, env, []string{"hello world"}); err != nil || !strings.Contains(res.Text, "message") {
		t.Fatalf("search: %v %q", err, res.Text)
	}
	// participants-status.
	if res, err := cliStatusList(ctx, env, nil); err != nil || !strings.Contains(res.Text, agentID) {
		t.Fatalf("participants-status: %v %q", err, res.Text)
	}
	// leave.
	if res, err := cliLeave(ctx, env, []string{convoID}); err != nil || !strings.Contains(res.Text, "left") {
		t.Fatalf("leave: %v %q", err, res.Text)
	}
	var members []string
	_ = s.Pool.QueryRow(ctx, `SELECT members FROM conversations WHERE id=$1`, convoID).Scan(&members)
	for _, m := range members {
		if m == agentID {
			t.Fatal("agent still a member after leave")
		}
	}
}
