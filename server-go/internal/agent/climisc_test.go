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

func TestPullGroupAndShipTasks(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, companyID := seedMemoryFixture(t, s, ctx)
	human := "human-" + shortID()
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status) VALUES ($1,$2,'human','H','H','#00f','avail')`,
		human, companyID); err != nil {
		t.Fatal(err)
	}
	env := &CliEnv{Store: s, Redis: r, AgentID: agentID, CompanyID: companyID}

	fresh := "fresh-" + shortID()
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status) VALUES ($1,$2,'agent','Fresh','F','#0f0','avail')`,
		fresh, companyID); err != nil {
		t.Fatal(err)
	}

	res, err := cliPullGroup(ctx, env, []string{
		"triage huddle", "--members", fresh + "," + human,
		"--reason", "flaky tests", "--say", "let's triage the flaky tests now",
	})
	if err != nil || res.ExitCode != 0 || !strings.Contains(res.Text, "pulled") {
		t.Fatalf("pull-group: %v %q", err, res.Text)
	}
	var convoID string
	if err := s.Pool.QueryRow(ctx,
		`SELECT id FROM conversations WHERE tag='fresh-pulled' AND company_id=$1 ORDER BY created_at DESC LIMIT 1`,
		companyID).Scan(&convoID); err != nil {
		t.Fatal(err)
	}
	// Convening info row exists.
	if res, err := cliConveningInfo(ctx, env, []string{convoID}); err != nil || !strings.Contains(res.Text, "flaky tests") {
		t.Fatalf("convening: %v %q", err, res.Text)
	}
	// Second human-including pull inside cooldown → refused.
	res, err = cliPullGroup(ctx, env, []string{
		"another huddle", "--members", fresh + "," + human,
		"--reason", "again", "--say", "again",
	})
	if err == nil && res.ExitCode == 0 {
		t.Fatalf("cooldown must refuse second pull: %+v", res)
	}
	if !strings.Contains(res.Text, "rate-limited") {
		t.Fatalf("expected rate-limit text: %q", res.Text)
	}

	// tasks add/list/done.
	if res, err := cliTasks(ctx, env, []string{"add", "write the report"}); err != nil || !strings.Contains(res.Text, "added task") {
		t.Fatalf("tasks add: %v %q", err, res.Text)
	}
	var taskID string
	if err := s.Pool.QueryRow(ctx,
		`SELECT id FROM agent_tasks WHERE agent_id=$1 LIMIT 1`, agentID).Scan(&taskID); err != nil {
		t.Fatal(err)
	}
	out, _ := cliTasks(ctx, env, []string{"list"})
	if !strings.Contains(out.Text, "write the report") {
		t.Fatalf("tasks list: %q", out.Text)
	}
	if res, err := cliTasks(ctx, env, []string{"done", taskID}); err != nil || !strings.Contains(res.Text, "done") {
		t.Fatalf("tasks done: %v %q", err, res.Text)
	}

	// ship list (empty ok).
	if _, err := cliShip(ctx, env, nil); err != nil {
		t.Fatalf("ship: %v", err)
	}

	// follow on an unmuted convo is a no-op success.
	if res, err := cliFollow(ctx, env, []string{convoID}); err != nil || !strings.Contains(res.Text, "not muted") {
		t.Fatalf("follow: %v %q", err, res.Text)
	}

	// react toggles a reaction on the opening message.
	var msgID string
	if err := s.Pool.QueryRow(ctx,
		`SELECT id FROM messages WHERE conversation_id=$1 ORDER BY sequence ASC LIMIT 1`, convoID).Scan(&msgID); err != nil {
		t.Fatal(err)
	}
	if res, err := cliReact(ctx, env, []string{msgID, "👀"}); err != nil || !strings.Contains(res.Text, "added") {
		t.Fatalf("react add: %v %q", err, res.Text)
	}
	if res, err := cliReact(ctx, env, []string{msgID, "👀"}); err != nil || !strings.Contains(res.Text, "removed") {
		t.Fatalf("react remove: %v %q", err, res.Text)
	}
}
