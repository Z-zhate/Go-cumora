package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/document"
	"github.com/cuczhangyi/go-cumora/server-go/internal/objectstore"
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
	// --attach-text/--attach-bytes now materialize → they need storage.
	env.Store.SetAttachmentUploader(objectstore.NewLocal(t.TempDir()))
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

	// --attach with a nonexistent workspace path → hard error (the old
	// "treat the value as an image URL" behavior is gone).
	if res := run("reply", convoID, "see this", "--attach", "notes/missing.md"); res.ExitCode != 1 || !strings.Contains(res.Text, "workspace read") {
		t.Fatalf("attach missing path: %+v", res)
	}
	var agentMsgs int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM messages
		 WHERE conversation_id=$1 AND author_id=$2 AND kind='text'`, convoID, env.AgentID).Scan(&agentMsgs); err != nil {
		t.Fatal(err)
	}
	if agentMsgs != 0 {
		t.Fatalf("failed attach must not post a message, got %d rows", agentMsgs)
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
	// Materialized: real storage URL + size, not the old url:"" placeholder.
	if !strings.Contains(string(att2), `/uploads/attachments-`) || !strings.Contains(string(att2), `"size":`) {
		t.Fatalf("attach-text not materialized: %s", att2)
	}

	// --attach-bytes <name> --bytes-b64 <b64> [--bytes-mime] → materialized
	// img attachment (real bytes in storage, kind from the mime).
	res3 := run("reply", convoID, "bytes body", "--attach-bytes", "pic.png",
		"--bytes-b64", "iVBORw0KGgo=", "--bytes-mime", "image/png")
	if res3.ExitCode != 0 {
		t.Fatalf("attach-bytes: %+v", res3)
	}
	var att3 []byte
	if err := pool.QueryRow(ctx, `
		SELECT attachment FROM messages
		 WHERE conversation_id=$1 AND author_id=$2 AND kind='text'
		 ORDER BY sequence DESC LIMIT 1`, convoID, env.AgentID).Scan(&att3); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(att3), `"img"`) || !strings.Contains(string(att3), `/uploads/attachments-`) || !strings.Contains(string(att3), "image/png") {
		t.Fatalf("attach-bytes: %s", att3)
	}

	// --generate-image without a key → legacy 503 text.
	t.Setenv("DASHSCOPE_API_KEY", "")
	if res := run("reply", convoID, "gen", "--generate-image", "a cat"); res.ExitCode != 1 || !strings.Contains(res.Text, "not configured") {
		t.Fatalf("generate-image unconfigured: %+v", res)
	}
	t.Log("CLI attachment flavors OK: --attach/--attach-text/--generate-image")
}

// TestCLIReplyGenerateImage exercises the DashScope backend behind an
// httptest mock: generation response carries an image URL on the same
// mock host, which serves 1px PNG bytes. Asserts the reply posts with
// a materialized img attachment.
func TestCLIReplyGenerateImage(t *testing.T) {
	env, pool, ctx, convoID, _ := cliTestEnv(t)
	env.Store.SetAttachmentUploader(objectstore.NewLocal(t.TempDir()))
	var mockURL string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/services/aigc/multimodal-generation/generation", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"output":{"choices":[{"message":{"role":"assistant","content":[{"type":"image","image":"%s/pic.png"}]}}]}}`, mockURL)
	})
	mux.HandleFunc("/pic.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write([]byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	mockURL = srv.URL
	t.Setenv("DASHSCOPE_API_KEY", "test-key")
	t.Setenv("DASHSCOPE_BASE_URL", srv.URL)
	t.Setenv("IMAGE_GEN_MODEL", "qwen-image-3.0")
	_, _ = Inbox(ctx, env.Store, env.AgentID, convoID, false)
	res, err := RunCLI(ctx, env, []string{"reply", convoID, "here is your image", "--generate-image", "a cat"})
	if err != nil {
		t.Fatalf("RunCLI: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("generate-image: %+v", res)
	}
	var att []byte
	if err := pool.QueryRow(ctx, `
		SELECT attachment FROM messages
		 WHERE conversation_id=$1 AND author_id=$2 AND kind='text'
		 ORDER BY sequence DESC LIMIT 1`, convoID, env.AgentID).Scan(&att); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(att), `"img"`) || !strings.Contains(string(att), `/uploads/attachments-`) {
		t.Fatalf("generate-image not materialized: %s", att)
	}
}

// TestReplyAttachWorkspaceFile: --attach of a non-doc workspace file
// materializes a real attachment (url/key/kind/mime/size) whose stored
// bytes match the workspace body — the frontend's download-card shape.
func TestReplyAttachWorkspaceFile(t *testing.T) {
	env, pool, ctx, convoID, _ := cliTestEnv(t)
	dir := t.TempDir()
	env.Store.SetAttachmentUploader(objectstore.NewLocal(dir))
	const csvBody = "a,b\n1,2\n"
	if err := env.Store.WorkspaceWrite(ctx, env.AgentID, "notes/data.csv", csvBody, env.CompanyID); err != nil {
		t.Fatal(err)
	}
	_, _ = Inbox(ctx, env.Store, env.AgentID, convoID, false)
	res, err := RunCLI(ctx, env, []string{"reply", convoID, "data attached", "--attach", "notes/data.csv"})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("reply: %v %+v", err, res)
	}
	var attRaw []byte
	if err := pool.QueryRow(ctx, `
		SELECT attachment FROM messages
		 WHERE conversation_id=$1 AND author_id=$2 AND kind='text'
		 ORDER BY sequence DESC LIMIT 1`, convoID, env.AgentID).Scan(&attRaw); err != nil {
		t.Fatal(err)
	}
	var att struct {
		URL  string `json:"url"`
		Key  string `json:"key"`
		Kind string `json:"kind"`
		Mime string `json:"mime"`
		Size int    `json:"size"`
	}
	if err := json.Unmarshal(attRaw, &att); err != nil {
		t.Fatalf("attachment json: %s", attRaw)
	}
	if att.URL != "/uploads/"+att.Key || !strings.HasPrefix(att.Key, "attachments-") || !strings.HasSuffix(att.Key, ".csv") {
		t.Fatalf("url/key: %+v", att)
	}
	if att.Kind != "file" || att.Mime != "text/csv" || att.Size != len(csvBody) {
		t.Fatalf("kind/mime/size: %+v", att)
	}
	data, err := os.ReadFile(filepath.Join(dir, att.Key))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != csvBody {
		t.Fatalf("stored content mismatch: %q", data)
	}
}

// TestReplyAttachWorkspaceDocCard: --attach of a .md workspace file
// pins a Document to the conversation and appends the doc_<id> token
// to the reply body — the frontend's DOCUMENT-card trigger. No
// attachment JSONB, no object-storage write.
func TestReplyAttachWorkspaceDocCard(t *testing.T) {
	env, pool, ctx, convoID, ns := cliTestEnv(t)
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM documents WHERE company_id=$1`, "c-"+ns) })
	env.DocRooms = document.NewManager(pool)
	const mdBody = "# Title\n\nBody line\n"
	if err := env.Store.WorkspaceWrite(ctx, env.AgentID, "notes/report.md", mdBody, env.CompanyID); err != nil {
		t.Fatal(err)
	}
	_, _ = Inbox(ctx, env.Store, env.AgentID, convoID, false)
	res, err := RunCLI(ctx, env, []string{"reply", convoID, "report attached", "--attach", "notes/report.md"})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("reply: %v %+v", err, res)
	}
	var body string
	var attachment []byte
	if err := pool.QueryRow(ctx, `
		SELECT body, attachment FROM messages
		 WHERE conversation_id=$1 AND author_id=$2 AND kind='text'
		 ORDER BY sequence DESC LIMIT 1`, convoID, env.AgentID).Scan(&body, &attachment); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(body, "report attached") {
		t.Fatalf("body lost the reply text: %q", body)
	}
	var docID string
	for _, f := range strings.Fields(body) {
		if strings.HasPrefix(f, "doc_") {
			docID = f
			break
		}
	}
	if docID == "" {
		t.Fatalf("body missing doc token: %q", body)
	}
	if attachment != nil {
		t.Fatalf("md attach must not set attachment jsonb: %s", attachment)
	}
	var title string
	var convoRef *string
	if err := pool.QueryRow(ctx,
		`SELECT title, conversation_id FROM documents WHERE id=$1`, docID).Scan(&title, &convoRef); err != nil {
		t.Fatalf("document row: %v", err)
	}
	if title != "report" || convoRef == nil || *convoRef != convoID {
		t.Fatalf("title/conversation: %q %v", title, convoRef)
	}
	// The workspace content was seeded into the doc room (visible via
	// the same ReadText surface `cgpool doc read` uses).
	seeded := env.DocRooms.ReadText(ctx, docID)
	if !strings.Contains(seeded, "Body line") {
		t.Fatalf("doc body was not seeded: %q", seeded)
	}
}

// TestReplyAttachOversizeRejected: a workspace file above the shared
// 25 MiB ceiling fails the whole reply with a size error and no
// message row lands.
func TestReplyAttachOversizeRejected(t *testing.T) {
	env, pool, ctx, convoID, _ := cliTestEnv(t)
	env.Store.SetAttachmentUploader(objectstore.NewLocal(t.TempDir()))
	big := strings.Repeat("x", objectstore.MaxAttachmentBytes+1)
	if err := env.Store.WorkspaceWrite(ctx, env.AgentID, "notes/big.bin", big, env.CompanyID); err != nil {
		t.Fatal(err)
	}
	_, _ = Inbox(ctx, env.Store, env.AgentID, convoID, false)
	res, err := RunCLI(ctx, env, []string{"reply", convoID, "too big", "--attach", "notes/big.bin"})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 1 || !strings.Contains(res.Text, "max 26214400") {
		t.Fatalf("oversize attach: %+v", res)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM messages
		 WHERE conversation_id=$1 AND author_id=$2 AND kind='text'`, convoID, env.AgentID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("oversize attach posted %d messages", n)
	}
}

// TestCLICalendarCreateInfersAgentTask: `calendar create` with --assignee but
// no --kind must produce an agent_task that actually fires. The CLI used to
// hardcode kind="personal", which silently defeated CalendarCreate's
// assignee/prompt inference and left a non-dispatching row.
func TestCLICalendarCreateInfersAgentTask(t *testing.T) {
	env, pool, ctx, _, _ := cliTestEnv(t)
	at := time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)

	res, err := RunCLI(ctx, env, []string{
		"calendar", "create", "Daily trend picks", "--at", at,
		"--assignee", env.AgentID, "--prompt", "post the shortlist",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("calendar create: %+v", res)
	}

	var kind, assignee, prompt string
	if err := pool.QueryRow(ctx, `
		SELECT kind, assignee_id, agent_prompt FROM calendar_events
		 WHERE company_id=$1 AND created_by=$2 ORDER BY created_at DESC LIMIT 1`,
		env.CompanyID, env.AgentID).Scan(&kind, &assignee, &prompt); err != nil {
		t.Fatal(err)
	}
	if kind != "agent_task" {
		t.Fatalf("kind = %q, want agent_task (assignee/prompt must infer it)", kind)
	}
	if assignee != env.AgentID || prompt != "post the shortlist" {
		t.Fatalf("assignee/prompt lost: %q / %q", assignee, prompt)
	}

	// An explicit --kind personal still wins, and a bogus kind is rejected
	// before any row lands.
	if res, err := RunCLI(ctx, env, []string{
		"calendar", "create", "Just a note", "--at", at, "--kind", "personal",
	}); err != nil || res.ExitCode != 0 {
		t.Fatalf("explicit personal: %+v err=%v", res, err)
	}
	if res, err := RunCLI(ctx, env, []string{
		"calendar", "create", "Bogus", "--at", at, "--kind", "nonsense",
	}); err != nil || res.ExitCode != 1 {
		t.Fatalf("bogus kind must fail: %+v err=%v", res, err)
	}
}
