package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// cliTestEnv builds a CliEnv over the real PG/Redis test stack with a
// seeded agent + conversation.
func cliTestEnv(t *testing.T) (*CliEnv, *pgxpool.Pool, context.Context, string, string) {
	t.Helper()
	pool, r, ctx := testPoolT(t)
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID, agentID, convoID := "c-"+ns, "agent-"+ns, "convo-"+ns
	seeds := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO companies (id, name, slug) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, []any{companyID, "Poc", companyID}},
		{`INSERT INTO participants (id, company_id, kind, name, initial, avatar_bg, status)
		  VALUES ($1,$2,'agent','Poc Agent','P','#f00','avail') ON CONFLICT DO NOTHING`, []any{agentID, companyID}},
		{`INSERT INTO participants (id, company_id, kind, name, initial, avatar_bg, status)
		  VALUES ($1,$2,'human','Human','H','#0ff','resting') ON CONFLICT DO NOTHING`, []any{"human-" + ns, companyID}},
		{`INSERT INTO conversations (id, kind, title, members, company_id) VALUES ($1,'direct','poc',$2::jsonb,$3)`,
			[]any{convoID, fmt.Sprintf(`["%s","%s"]`, agentID, "human-"+ns), companyID}},
		{`INSERT INTO conversation_counters (conversation_id, next_sequence) VALUES ($1, 2)`, []any{convoID}},
		{`INSERT INTO messages (id, conversation_id, author_id, kind, body, sequence, company_id)
		  VALUES ($1,$2,$3,'text','hello from human',1,$4)`, []any{"m-" + ns, convoID, "human-" + ns, companyID}},
	}
	for _, s := range seeds {
		if _, err := pool.Exec(ctx, s.q, s.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM agent_workspace WHERE agent_id=$1`,
			`DELETE FROM conversations WHERE company_id=$1`,
			`DELETE FROM conversation_counters WHERE conversation_id=$1`,
			`DELETE FROM messages WHERE conversation_id=$1`,
			`DELETE FROM participants WHERE company_id=$1`,
			`DELETE FROM companies WHERE id=$1`,
		} {
			_, _ = pool.Exec(ctx, q, companyID)
		}
	})
	env := &CliEnv{Store: &Store{Pool: pool}, Redis: r, AgentID: agentID, CompanyID: companyID}
	return env, pool, ctx, convoID, ns
}

// TestCLIUnifiedDispatch covers the unified command surface: workspace
// (virtual FS), inbox/status/glance reads, doc create, memory, dm, and
// reply — all through one RunCLI entry with the CLI text contract.
func TestCLIUnifiedDispatch(t *testing.T) {
	env, pool, ctx, convoID, ns := cliTestEnv(t)

	run := func(argv ...string) CliResult {
		t.Helper()
		res, err := RunCLI(ctx, env, argv)
		if err != nil {
			t.Fatalf("RunCLI %v: %v", argv, err)
		}
		return res
	}

	// workspace write → cat → ls → rm.
	if res := run("workspace", "write", "notes/todo.md", "one\ntwo"); res.ExitCode != 0 {
		t.Fatalf("workspace write: %+v", res)
	}
	if res := run("workspace", "cat", "notes/todo.md"); res.ExitCode != 0 || res.Text != "one\ntwo" {
		t.Fatalf("workspace cat: %+v", res)
	}
	if res := run("workspace", "ls"); res.ExitCode != 0 || !strings.Contains(res.Text, "notes/todo.md") {
		t.Fatalf("workspace ls: %+v", res)
	}
	if res := run("workspace", "rm", "notes/todo.md"); res.ExitCode != 0 {
		t.Fatalf("workspace rm: %+v", res)
	}
	if res := run("workspace", "cat", "notes/todo.md"); res.ExitCode != 1 {
		t.Fatalf("workspace cat after rm: %+v", res)
	}

	// inbox shows the human message; status lists the agent roster.
	if res := run("inbox"); res.ExitCode != 0 || !strings.Contains(res.Text, "hello from human") {
		t.Fatalf("inbox: %+v", res)
	}
	if res := run("status"); res.ExitCode != 0 || !strings.Contains(res.Text, "Poc Agent") {
		t.Fatalf("status: %+v", res)
	}
	if res := run("glance", convoID); res.ExitCode != 0 || !strings.Contains(res.Text, "hello from human") {
		t.Fatalf("glance: %+v", res)
	}

	// memory write via workspace path + memory list reads it back.
	if res := run("workspace", "write", "memory/note/poc.md", "remember this"); res.ExitCode != 0 {
		t.Fatalf("memory write: %+v", res)
	}
	if res := run("memory", "--about", "general"); res.ExitCode != 0 || !strings.Contains(res.Text, "remember this") {
		t.Fatalf("memory list: %+v", res)
	}

	// doc create (workspace-visible doc row).
	if res := run("doc", "create", "Summary", "--body", "the summary body"); res.ExitCode != 0 {
		t.Fatalf("doc create: %+v", res)
	}
	if res := run("docs"); res.ExitCode != 0 || !strings.Contains(res.Text, "Summary") {
		t.Fatalf("docs: %+v", res)
	}

	// dm to the human.
	if res := run("dm", "human-"+ns, "hello partner"); res.ExitCode != 0 {
		t.Fatalf("dm: %+v", res)
	}

	// reply after inbox advanced the seen baseline (mirrors the pod flow).
	_, _ = Inbox(ctx, env.Store, env.AgentID, convoID, false)
	res := run("reply", convoID, "thanks human")
	if res.ExitCode != 0 {
		t.Fatalf("reply: %+v", res)
	}
	if len(res.SideEffects) != 1 || res.SideEffects[0]["event"] != "message.posted" {
		t.Fatalf("reply side effect: %+v", res.SideEffects)
	}
	var body string
	if err := pool.QueryRow(ctx, `
		SELECT body FROM messages
		 WHERE conversation_id=$1 AND author_id=$2 AND kind='text'
		 ORDER BY sequence DESC LIMIT 1`, convoID, env.AgentID).Scan(&body); err != nil {
		t.Fatal(err)
	}
	if body != "thanks human" {
		t.Fatalf("reply body = %q", body)
	}

	// unknown subcommand → exit 1 with the usage text.
	if res := run("definitely-not-a-command"); res.ExitCode != 1 || !strings.Contains(res.Text, "unknown") {
		t.Fatalf("unknown cmd: %+v", res)
	}

	if res := run("poll", "create", convoID, "pick one", "--options", "a,b"); res.ExitCode != 0 || len(res.SideEffects) != 1 || res.SideEffects[0]["event"] != "message.posted" {
		t.Fatalf("poll create: %+v", res)
	}
	var pollMsg string
	if err := pool.QueryRow(ctx, `
		SELECT id FROM messages
		 WHERE conversation_id=$1 AND kind='poll'
		 ORDER BY sequence DESC LIMIT 1`, convoID).Scan(&pollMsg); err != nil {
		t.Fatalf("poll row: %v", err)
	}
	_, pollPayload, _, _, err := env.Store.PollShow(ctx, env.CompanyID, pollMsg, env.AgentID)
	if err != nil {
		t.Fatalf("poll show: %v", err)
	}
	if len(pollPayload.Options) == 0 {
		t.Fatal("poll has no options")
	}
	optID := pollPayload.Options[0].ID
	if res := run("poll", "vote", pollMsg, optID); res.ExitCode != 0 {
		t.Fatalf("poll vote: %+v", res)
	}
	if res := run("poll", "close", pollMsg); res.ExitCode != 0 {
		t.Fatalf("poll close: %+v", res)
	}

	// JSON shape of the result (wire contract for /runtime/cli).
	res = run("inbox")
	if !res.Ok || res.ExitCode != 0 {
		t.Fatalf("inbox ok flag: %+v", res)
	}
	raw, _ := json.Marshal(res)
	if !strings.Contains(string(raw), `"exitCode":0`) {
		t.Fatalf("result json: %s", raw)
	}
	t.Logf("CLI unified dispatch OK: workspace/doc/memory/dm/reply/poll all passed")
}

// TestCLIReplyAttachmentFlavors covers the reply attachment surface:
// --attach URL (img), --attach-text (file + body consumed), and the
// --generate-image 503. The attachment JSONB lands on the message row.
func TestCLIReplyAttachmentFlavors(t *testing.T) {
	env, pool, ctx, convoID, _ := cliTestEnv(t)
	run := func(argv ...string) CliResult {
		t.Helper()
		res, err := RunCLI(ctx, env, argv)
		if err != nil {
			t.Fatalf("RunCLI %v: %v", argv, err)
		}
		return res
	}
	// Advance seen baseline so replies aren't HELD.
	_, _ = Inbox(ctx, env.Store, env.AgentID, convoID, false)

	// --attach <url> → img attachment JSONB.
	if res := run("reply", convoID, "see this", "--attach", "https://x.test/pic.png"); res.ExitCode != 0 {
		t.Fatalf("attach url: %+v", res)
	}
	var attRaw []byte
	if err := pool.QueryRow(ctx, `
		SELECT attachment FROM messages
		 WHERE conversation_id=$1 AND author_id=$2 AND kind='text'
		 ORDER BY sequence DESC LIMIT 1`, convoID, env.AgentID).Scan(&attRaw); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(attRaw), `"img"`) || !strings.Contains(string(attRaw), "pic.png") {
		t.Fatalf("attachment: %s", attRaw)
	}

	// --attach-text <name> <content> → body consumed, file attachment.
	res2 := run("reply", convoID, "file body here", "--attach-text", "report.txt")
	t.Logf("attach-text response: %+v", res2)
	if res2.ExitCode != 0 {
		t.Fatalf("attach-text: %+v", res2)
	}
	var att2 []byte
	if err := pool.QueryRow(ctx, `
		SELECT attachment FROM messages
		 WHERE conversation_id=$1 AND author_id=$2 AND kind='text'
		 ORDER BY sequence DESC LIMIT 1`, convoID, env.AgentID).Scan(&att2); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(att2), `"file"`) || !strings.Contains(string(att2), "report.txt") {
		t.Fatalf("attach-text: %s", att2)
	}

	// --generate-image → 503 (no image model on the Go tier).
	if res := run("reply", convoID, "gen", "--generate-image", "a cat"); res.ExitCode != 1 || !strings.Contains(res.Text, "not configured") {
		t.Fatalf("generate-image: %+v", res)
	}
	t.Log("CLI attachment flavors OK: --attach/--attach-text/--generate-image")
}
