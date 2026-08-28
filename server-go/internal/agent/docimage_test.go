package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/document"
)

// TestCLIDocImageInsertAndDelete covers doc image/image-delete end to
// end (cli.ts parity): absolute insert, anchored insert + anchor-miss
// hard error, delete by src/src-contains/alt, and the tenant gate.
func TestCLIDocImageInsertAndDelete(t *testing.T) {
	pool, rdb, ctx := testPoolT(t) // Redis is required for ClaimWork inside DocCreate.
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID, agentID := "c-"+ns, "agent-"+ns
	if _, err := pool.Exec(ctx, `INSERT INTO companies (id,name,slug) VALUES ($1,'p','p') ON CONFLICT DO NOTHING`, companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status) VALUES ($1,$2,'agent','A','A','#0af','resting')`, agentID, companyID); err != nil {
		t.Fatal(err)
	}
	// Create a doc via DocCreate (worklog-gated path).
	store := &Store{Pool: pool}
	env := &CliEnv{Store: store, Redis: rdb, AgentID: agentID, CompanyID: companyID, DocRooms: document.NewManager(pool)}
	res, err := RunCLI(ctx, env, []string{"doc", "create", "Illustrated", "--body", "hello target block"})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("doc create: %+v", res)
	}
	// Find the doc id from the create output ("created <id>").
	docID := strings.TrimSpace(strings.SplitN(strings_TrimPrefix(res.Text, "created document "), ":", 2)[0])
	if docID == res.Text || docID == "" {
		t.Fatalf("doc create output: %q", res.Text)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM documents WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM participants WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
	})

	run := func(argv ...string) CliResult {
		t.Helper()
		r, err := RunCLI(ctx, env, argv)
		if err != nil {
			t.Fatalf("RunCLI %v: %v", argv, err)
		}
		return r
	}

	// Absolute insert at end.
	r := run("doc", "image", docID, "https://x.test/a.png", "--alt", "alpha")
	if r.ExitCode != 0 || !strings_Contains(r.Text, "at end") {
		t.Fatalf("image end: %+v", r)
	}
	// Absolute insert at start.
	// Absolute insert at start (must use --at start; default without the
	// flag is end, mirroring rooms.ts / cli.ts doc image behavior).
	r = run("doc", "image", docID, "https://x.test/top.png", "--at", "start")
	if r.ExitCode != 0 || !strings_Contains(r.Text, "at start") {
		t.Fatalf("image start: %+v", r)
	}
	// Anchored insert after the text block. DocCreate writes the body
	// straight to messages.body, leaving the Yjs fragment empty — seed
	// the anchor text by running an append op through ApplyAgentEdit
	// directly, then issue the image CLI.
	if _, err := env.DocRooms.ApplyAgentEdit(ctx, docID, env.AgentID, []document.AgentEditOp{{
		Kind: "append", Text: "hello target block",
	}}); err != nil {
		t.Fatalf("seed anchor: %v", err)
	}
	r = run("doc", "image", docID, "https://x.test/b.png", "--after", "hello target block")
	if r.ExitCode != 0 || !strings_Contains(r.Text, "after block containing") {
		t.Fatalf("image after: %+v", r)
	}
	// Anchor miss = HARD error (no fallback, no insert).
	r = run("doc", "image", docID, "https://x.test/c.png", "--replace", "no such snippet anywhere")
	if r.ExitCode != 1 || !strings_Contains(r.Text, "anchor not found") {
		t.Fatalf("anchor miss: %+v", r)
	}
	r = run("doc", "image", docID, "https://x.test/d.png", "--after", "a", "--before", "b")
	if r.ExitCode != 1 || !strings_Contains(r.Text, "pass only one of") {
		t.Fatalf("multi anchor: %+v", r)
	}
	// Non-http src rejected.
	r = run("doc", "image", docID, "ftp://x.test/e.png")
	if r.ExitCode != 1 || !strings_Contains(r.Text, "http(s)://") {
		t.Fatalf("bad src: %+v", r)
	}

	// Delete by exact src.
	r = run("doc", "image-delete", docID, "--src", "https://x.test/a.png")
	if r.ExitCode != 0 || !strings_Contains(r.Text, "deleted 1 image") {
		t.Fatalf("delete src: %+v", r)
	}
	// Delete by substring.
	r = run("doc", "image-delete", docID, "--src-contains", "top.png")
	if r.ExitCode != 0 || !strings_Contains(r.Text, "deleted 1 image") {
		t.Fatalf("delete contains: %+v", r)
	}
	// No match → error.
	r = run("doc", "image-delete", docID, "--src", "https://x.test/gone.png")
	if r.ExitCode != 1 || !strings_Contains(r.Text, "no images") {
		t.Fatalf("delete no match: %+v", r)
	}
	// Multiple criteria rejected.
	r = run("doc", "image-delete", docID, "--src", "a", "--alt", "b")
	if r.ExitCode != 1 || !strings_Contains(r.Text, "pass only one") {
		t.Fatalf("multi criterion: %+v", r)
	}
	// Tenant gate: doc in another company → not found.
	other := &CliEnv{Store: store, AgentID: agentID, CompanyID: "c-other-" + ns, DocRooms: env.DocRooms}
	or, err := RunCLI(ctx, other, []string{"doc", "image", docID, "https://x.test/z.png"})
	if err != nil {
		t.Fatal(err)
	}
	if or.ExitCode != 1 || !strings_Contains(or.Text, "not found") {
		t.Fatalf("tenant gate: %+v", or)
	}
	t.Log("doc image/image-delete OK: absolute/anchored/anchor-miss/delete matrix")
}

// Aliases so the test reads cleanly without importing strings at top
// (keeps the diff minimal — the file already has fmt/testing/time).
func strings_Contains(s, sub string) bool { return len(s) >= len(sub) && containsSub(s, sub) }
func strings_TrimPrefix(s, p string) string {
	if len(s) >= len(p) && s[:len(p)] == p {
		return s[len(p):]
	}
	return s
}
func containsSub(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

var _ = context.Background
