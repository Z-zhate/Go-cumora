package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/document"
)

func seedDocFixture(t *testing.T, s *Store, ctx context.Context) (agentA, agentB, companyID string) {
	t.Helper()
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID = "c-" + ns
	agentA, agentB = "agent-a-"+ns, "agent-b-"+ns
	seeds := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO companies (id,name,slug) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, []any{companyID, "Poc", companyID}},
		{`INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status) VALUES
		  ($1,$2,'agent','Agent A','A','#f00','avail'),
		  ($3,$2,'agent','Agent B','B','#0f0','avail')
		  ON CONFLICT DO NOTHING`, []any{agentA, companyID, agentB}},
	}
	for _, s2 := range seeds {
		if _, err := s.Pool.Exec(ctx, s2.q, s2.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	t.Cleanup(func() {
		_, _ = s.Pool.Exec(ctx, `DELETE FROM documents WHERE company_id=$1`, companyID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM participants WHERE company_id=$1`, companyID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM conversations WHERE company_id=$1`, companyID)
	})
	return agentA, agentB, companyID
}

func TestDocCreateAndList(t *testing.T) {
	s, r, ctx := testStack(t)
	agentA, _, companyID := seedDocFixture(t, s, ctx)

	res, err := DocCreate(ctx, s, document.NewManager(s.Pool), r, agentA, companyID, "Q3 Plan", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Held || !strings.HasPrefix(res.DocID, "doc_") {
		t.Fatalf("create: %+v", res)
	}

	out, err := Doc(ctx, s, companyID, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "1 document(s):") || !strings.Contains(out, "Q3 Plan") {
		t.Fatalf("ls: %q", out)
	}
}

func TestDocDuplicateGate(t *testing.T) {
	s, r, ctx := testStack(t)
	agentA, agentB, companyID := seedDocFixture(t, s, ctx)

	// Agent A creates; agent B tries the same title (case/whitespace
	// variant) within 15 minutes → HELD with exit-code-2 semantics.
	if _, err := DocCreate(ctx, s, document.NewManager(s.Pool), r, agentA, companyID, "Q3 Plan", "", false); err != nil {
		t.Fatal(err)
	}
	res, err := DocCreate(ctx, s, document.NewManager(s.Pool), r, agentB, companyID, "  q3  plan  ", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Held || !strings.Contains(res.Reason, "HELD") {
		t.Fatalf("duplicate gate: %+v", res)
	}
	var count int
	_ = s.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM documents WHERE company_id=$1`, companyID).Scan(&count)
	if count != 1 {
		t.Fatalf("duplicate doc created: %d", count)
	}

	// The HELD envelope armed the doc-create hold token: a considered
	// --force acknowledges the shown state and passes (Node semantics —
	// preemptive force is only ignored when no HELD has armed it).
	res, err = DocCreate(ctx, s, document.NewManager(s.Pool), r, agentB, companyID, "q3 plan", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Held {
		t.Fatalf("armed --force should create: %+v", res)
	}
	var count2 int
	_ = s.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM documents WHERE company_id=$1`, companyID).Scan(&count2)
	if count2 != 2 {
		t.Fatalf("forced doc count = %d, want 2", count2)
	}
}

func TestDocInFlightClaim(t *testing.T) {
	s, r, ctx := testStack(t)
	agentA, agentB, companyID := seedDocFixture(t, s, ctx)

	// A holds the claim; B's create loses the claim → HELD before any
	// table write. Simulate by taking the worklog claim manually.
	scope := "tenant:" + companyID
	if _, err := ClaimWork(ctx, r, scope, agentA, "doc-create", "Shared Doc", time.Minute); err != nil {
		t.Fatal(err)
	}
	res, err := DocCreate(ctx, s, document.NewManager(s.Pool), r, agentB, companyID, "Shared Doc", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Held || !strings.Contains(res.Reason, agentA) {
		t.Fatalf("in-flight claim: %+v", res)
	}
}

func TestDocReadAppendPrependReplaceRenameDelete(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, companyID := seedMemoryFixture(t, s, ctx)
	env := &CliEnv{Store: s, Redis: r, DocRooms: document.NewManager(s.Pool), AgentID: agentID, CompanyID: companyID}

	res, err := cliDoc(ctx, env, []string{"create", "My Doc", "--body", "first body"})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("create: %v %+v", err, res)
	}
	docID := strings.TrimSpace(strings.SplitN(strings.TrimPrefix(res.Text, "created document "), ":", 2)[0])

	res, err = cliDoc(ctx, env, []string{"read", docID})
	if err != nil || res.ExitCode != 0 || !strings.Contains(res.Text, "first body") {
		t.Fatalf("read: %v %+v", err, res)
	}
	res, err = cliDoc(ctx, env, []string{"append", docID, "second line"})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("append: %v %+v", err, res)
	}
	res, err = cliDoc(ctx, env, []string{"prepend", docID, "zeroth line"})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("prepend: %v %+v", err, res)
	}
	res, _ = cliDoc(ctx, env, []string{"read", docID})
	z := strings.Index(res.Text, "zeroth line")
	f := strings.Index(res.Text, "first body")
	sc := strings.Index(res.Text, "second line")
	if z < 0 || f < 0 || sc < 0 || !(z < f && f < sc) {
		t.Fatalf("order wrong: %q", res.Text)
	}
	res, err = cliDoc(ctx, env, []string{"replace", docID, "--find", "second line", "--replace", "final line"})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("replace: %v %+v", err, res)
	}
	res, err = cliDoc(ctx, env, []string{"rename", docID, "Renamed"})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("rename: %v %+v", err, res)
	}
	var title string
	if err := s.Pool.QueryRow(ctx, `SELECT title FROM documents WHERE id=$1`, docID).Scan(&title); err != nil || title != "Renamed" {
		t.Fatalf("title=%q err=%v", title, err)
	}
	human := "human-" + shortID()
	if _, err := s.Pool.Exec(ctx, `UPDATE documents SET created_by=$2 WHERE id=$1`, docID, human); err != nil {
		t.Fatal(err)
	}
	res, err = cliDoc(ctx, env, []string{"delete", docID})
	if err != nil || res.ExitCode != 1 || !strings.Contains(res.Text, "only the creator") {
		t.Fatalf("non-creator delete must fail: %v %+v", err, res)
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE documents SET created_by=$2 WHERE id=$1`, docID, agentID); err != nil {
		t.Fatal(err)
	}
	res, err = cliDoc(ctx, env, []string{"rm", docID})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("creator rm: %v %+v", err, res)
	}
	res, _ = cliDoc(ctx, env, []string{"read", docID})
	if res.ExitCode == 0 {
		t.Fatalf("deleted doc still readable: %+v", res)
	}
}
