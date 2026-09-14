package agent

import (
	"context"
	"strings"
	"testing"
)

// seedMemoryFixtureWithUsers extends seedMemoryFixture with a users row + company_members link.
func seedMemoryFixtureWithUsers(t *testing.T, s *Store, ctx context.Context) (agentID, companyID, userID string) {
	t.Helper()
	aID, cID := seedMemoryFixture(t, s, ctx)
	agentID, companyID = aID, cID
	userID = "user-" + strings.TrimPrefix(agentID, "agent-")
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO users (id, email, display_name, password_hash) VALUES ($1, $2, $3, 'scrypt:demo:demo')`,
		userID, userID+"@cgpool.invalid", "Test User"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO company_members (company_id, user_id, role) VALUES ($1, $2, 'member')`,
		companyID, userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.Pool.Exec(ctx, `DELETE FROM company_members WHERE user_id=$1`, userID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, userID)
	})
	return
}

func TestEmailWhoamiAndContacts(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, companyID, _ := seedMemoryFixtureWithUsers(t, s, ctx)
	t.Setenv("EMAIL_DOMAIN", "cgpool.invalid")
	env := &CliEnv{Store: s, Redis: r, Sink: nil, AgentID: agentID, CompanyID: companyID}

	res, err := cliEmail(ctx, env, []string{"whoami"})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("whoami: %v %+v", err, res)
	}
	if !strings.Contains(res.Text, "cgpool.invalid") {
		t.Fatalf("whoami: %q", res.Text)
	}

	res, err = cliEmail(ctx, env, []string{"inbox"})
	if err != nil || !strings.Contains(res.Text, "no email threads") {
		t.Fatalf("inbox empty: %v %+v", err, res)
	}

	res, err = cliContacts(ctx, env, nil)
	if err != nil || res.ExitCode != 0 || !strings.HasPrefix(res.Text, "  ") {
		t.Fatalf("contacts: %v %+v", err, res)
	}

	res, err = cliContacts(ctx, env, []string{"user"})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("contacts filtered: %v %+v", err, res)
	}
	if !strings.Contains(res.Text, "user-") {
		t.Fatalf("filtered contacts: %q", res.Text)
	}
}

func TestEmailInboxAndShow(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, companyID, _ := seedMemoryFixtureWithUsers(t, s, ctx)

	convoID := "conv-email-" + shortID()
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO conversations (id, company_id, kind, title, members)
		VALUES ($1, $2, 'email', 'hello world', $3::jsonb)`,
		convoID, companyID, []string{agentID}); err != nil {
		t.Fatal(err)
	}
	for i, body := range []string{"first take", "second take"} {
		if _, err := s.Pool.Exec(ctx, `
			INSERT INTO messages (id, conversation_id, author_id, kind, body, sequence, company_id)
			VALUES ($1, $2, $3, 'text', $4, $5, $6)`,
			"msg-"+shortID(), convoID, agentID, body, i+1, companyID); err != nil {
			t.Fatal(err)
		}
	}

	env := &CliEnv{Store: s, Redis: r, Sink: nil, AgentID: agentID, CompanyID: companyID}

	res, err := cliEmail(ctx, env, []string{"inbox"})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("inbox: %v %+v", err, res)
	}
	if !strings.Contains(res.Text, convoID) || !strings.Contains(res.Text, "hello world") {
		t.Fatalf("inbox: %q", res.Text)
	}

	res, err = cliEmail(ctx, env, []string{"show", convoID})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("show: %v %+v", err, res)
	}
	if !strings.Contains(res.Text, "first take") || !strings.Contains(res.Text, "second take") {
		t.Fatalf("thread: %q", res.Text)
	}

	otherID, _ := seedMemoryFixture(t, s, ctx)
	otherEnv := &CliEnv{Store: s, Redis: r, Sink: nil, AgentID: otherID, CompanyID: otherID}
	// Cross-tenant show should not leak the conversation content.
	res, err = cliEmail(ctx, otherEnv, []string{"show", convoID})
	if err != nil {
		t.Fatalf("cross-tenant show err: %v", err)
	}
	if strings.Contains(res.Text, "first take") || strings.Contains(res.Text, "second take") {
		t.Fatalf("cross-tenant show leaked content: %q", res.Text)
	}
}
func TestMemoryNotePinDeleteCLI(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, companyID := seedMemoryFixture(t, s, ctx)
	env := &CliEnv{Store: s, Redis: r, AgentID: agentID, CompanyID: companyID}

	res, err := cliMemoryNote(ctx, env, []string{"note", "remembers the launch date", "--about", "launch"})
	if err != nil || res.ExitCode != 0 || !strings.HasPrefix(res.Text, "saved memory mem-") {
		t.Fatalf("note: %v %+v", err, res)
	}
	id := strings.TrimSpace(strings.TrimPrefix(res.Text, "saved memory "))

	// Row landed with meta kind/about.
	var body string
	var meta map[string]any
	if err := s.Pool.QueryRow(ctx,
		`SELECT body, meta FROM agent_workspace WHERE agent_id=$1 AND path LIKE $2`,
		agentID, "memory/%/"+id+".md").Scan(&body, &meta); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, "launch date") || meta["about"] != "launch" {
		t.Fatalf("row: %q %v", body, meta)
	}

	// Pin toggles true.
	res, err = cliMemoryPinDelete(ctx, env, []string{"pin", id})
	if err != nil || res.ExitCode != 0 || !strings.Contains(res.Text, "pinned: true") {
		t.Fatalf("pin: %v %+v", err, res)
	}
	// Toggle back to false.
	res, _ = cliMemoryPinDelete(ctx, env, []string{"pin", id})
	if !strings.Contains(res.Text, "pinned: false") {
		t.Fatalf("unpin: %q", res.Text)
	}
	// Delete removes the row.
	res, err = cliMemoryPinDelete(ctx, env, []string{"delete", id})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("delete: %v %+v", err, res)
	}
	var n int
	_ = s.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM agent_workspace WHERE agent_id=$1 AND path LIKE $2`,
		agentID, "memory/%/"+id+".md").Scan(&n)
	if n != 0 {
		t.Fatalf("row survived delete")
	}
}

func TestEmailSendAndReplyCLI(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, companyID, _ := seedMemoryFixtureWithUsers(t, s, ctx)
	env := &CliEnv{Store: s, Redis: r, AgentID: agentID, CompanyID: companyID}

	res, err := cliEmailSend(ctx, env, []string{
		"send", "--to", "partner@x.test",
		"--subject", "hello there", "--body", "first note",
	})
	if err != nil || res.ExitCode != 0 || !strings.Contains(res.Text, "sent") {
		t.Fatalf("send: %v %+v", err, res)
	}

	// The thread + message landed.
	var convoID string
	if err := s.Pool.QueryRow(ctx,
		`SELECT conversation_id FROM email_messages ORDER BY created_at DESC LIMIT 1`).Scan(&convoID); err != nil {
		t.Fatal(err)
	}
	var mbody string
	if err := s.Pool.QueryRow(ctx, `
		SELECT m.body FROM messages m WHERE m.conversation_id=$1 AND m.author_id=$2
		ORDER BY m.sequence DESC LIMIT 1`, convoID, agentID).Scan(&mbody); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(mbody, "first note") {
		t.Fatalf("sent body: %q", mbody)
	}
	var esubject, edir string
	if err := s.Pool.QueryRow(ctx,
		`SELECT subject, direction FROM email_messages WHERE conversation_id=$1 ORDER BY created_at ASC LIMIT 1`,
		convoID).Scan(&esubject, &edir); err != nil || esubject != "hello there" || edir != "out" {
		t.Fatalf("email_messages row: %q %q err=%v", esubject, edir, err)
	}

	// Reply to that message.
	var msgID string
	if err := s.Pool.QueryRow(ctx,
		`SELECT message_id FROM email_messages WHERE conversation_id=$1 LIMIT 1`, convoID).Scan(&msgID); err != nil {
		t.Fatal(err)
	}
	res, err = cliEmailReplyToMessage(ctx, env, []string{"reply", msgID, "--body", "and my reply"})
	if err != nil || res.ExitCode != 0 || !strings.Contains(res.Text, "replied in") {
		t.Fatalf("reply: %v %+v", err, res)
	}
	var n int
	_ = s.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM messages WHERE conversation_id=$1 AND author_id=$2`, convoID, agentID).Scan(&n)
	if n < 2 {
		t.Fatalf("reply count=%d, want >=2", n)
	}

	// Reply to unknown message id fails.
	res, err = cliEmailReplyToMessage(ctx, env, []string{"reply", "msg-nope", "--body", "x"})
	if err == nil && res.ExitCode == 0 {
		t.Fatalf("unknown reply must fail: %+v", res)
	}
}
