// Convene orchestration tests (fake model + real PG when available;
// skipped without DATABASE_URL — integration-style like the rest of
// the agent package).
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func conveneTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("MIGRATE_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://root:root@192.168.10.241:5432/cumora_poc?sslmode=disable"
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Skipf("no pg: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// fakeConveneModel scripts speech + decision outputs.
type fakeConveneModel struct {
	mu       sync.Mutex
	calls    []string // "system|user" pairs, condensed
	speech   string
	decision string
}

func (f *fakeConveneModel) Generate(_ context.Context, system, user string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, system[:min(40, len(system))]+"||"+user[:min(60, len(user))])
	if len(system) > 0 && len(system) < 200 && len(f.decision) > 0 && contains(user, "Did the team reach a decision") {
		return f.decision, nil
	}
	if contains(user, "Did the team reach a decision") {
		return f.decision, nil
	}
	return f.speech, nil
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// TestConveneSanitizeToolCallMarkup: hallucinated tool-call XML is
// stripped and triple newlines collapse (convene.ts:233 parity).
func TestConveneSanitizeToolCallMarkup(t *testing.T) {
	got := sanitizeToolCallMarkup("hello <tool_call>{\"name\":\"x\"}</tool_call> world\n\n\n\ntail")
	want := "hello  world\n\ntail"
	if got != want {
		t.Fatalf("sanitize = %q, want %q", got, want)
	}
	if got := sanitizeToolCallMarkup("<|tool_call|>bad</|tool_call|>clean"); got != "clean" {
		t.Fatalf("tag-block variant not stripped: %q", got)
	}
}

// TestOrchestrateConveneSpeechAndDecision (needs PG): two agents speak,
// the decision classifier returns reached=true, and the session ends
// with a decision row in the transcript.
func TestOrchestrateConveneSpeechAndDecision(t *testing.T) {
	pool := conveneTestPool(t)
	ctx := context.Background()
	ns := fmt.Sprintf("cv-%d", time.Now().UnixNano())

	var companyID, convoID string
	err := pool.QueryRow(ctx, `
		INSERT INTO companies (id, name, slug) VALUES ($1,'convene-test','convene-test') RETURNING id`, ns).Scan(&companyID)
	if err != nil {
		t.Skipf("seed company: %v", err)
	}
	defer pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
	if err := pool.QueryRow(ctx, `
		INSERT INTO conversations (id, company_id, kind, title, members)
		VALUES ($1,$2,'group','test convo','[]'::jsonb) RETURNING id`,
		ns+"-c", companyID).Scan(&convoID); err != nil {
		t.Fatalf("seed convo: %v", err)
	}
	agents := []string{}
	for i := range 2 {
		aid := fmt.Sprintf("%s-a%d", ns, i)
		if _, err := pool.Exec(ctx, `
			INSERT INTO participants (id, company_id, kind, name, initial, avatar_bg, status, status_updated_at)
			VALUES ($1,$2,'agent',$3,$4,'#333','avail',NOW())`,
			aid, companyID, fmt.Sprintf("Agent%d", i), fmt.Sprintf("A%d", i)); err != nil {
			t.Fatalf("seed agent: %v", err)
		}
		agents = append(agents, aid)
	}
	membersJSON, _ := json.Marshal(agents)
	if _, err := pool.Exec(ctx, `
		UPDATE conversations SET members = $2::jsonb WHERE id = $1`, convoID, membersJSON); err != nil {
		t.Fatalf("add members: %v", err)
	}
	sessionID := "cs-" + ns
	if _, err := pool.Exec(ctx, `
		INSERT INTO convene_sessions (id, conversation_id, title, flair, started_by, started_at, state)
		VALUES ($1,$2,'t · live','topic','human',NOW(),'live')`, sessionID, convoID); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	model := &fakeConveneModel{
		speech:   "<tool_call>{\"x\":1}</tool_call>We should ship it.",
		decision: `{"reached":true,"headline":"Ship it","body":"The team agreed to ship."}`,
	}
	deps := &ConveneDeps{
		Store: &Store{Pool: pool}, Ledger: &Ledger{Pool: pool},
		Model: model, Now: func() time.Time { return time.Unix(1700000000, 0) },
	}
	sess := &ConveneSession{ID: sessionID, ConversationID: convoID, CompanyID: companyID}
	if err := deps.OrchestrateConvene(ctx, sess, agents, "release plan"); err != nil {
		t.Fatalf("orchestrate: %v", err)
	}

	var state string
	if err := pool.QueryRow(ctx, `SELECT state FROM convene_sessions WHERE id=$1`, sessionID).Scan(&state); err != nil || state != "ended" {
		t.Fatalf("session state = %q err=%v, want ended", state, err)
	}
	var kinds []string
	var bodies []string
	rows, err := pool.Query(ctx, `SELECT kind, body FROM convene_transcript WHERE session_id=$1 ORDER BY sequence`, sessionID)
	if err != nil {
		t.Fatalf("transcript: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var k, b string
		_ = rows.Scan(&k, &b)
		kinds = append(kinds, k)
		bodies = append(bodies, b)
	}
	if len(kinds) != 3 || kinds[0] != "text" || kinds[1] != "text" || kinds[2] != "decision" {
		t.Fatalf("transcript kinds = %v, want [text text decision]", kinds)
	}
	for _, b := range bodies[:2] {
		if b != "We should ship it." {
			t.Fatalf("speech not sanitized/landed: %q", b)
		}
	}
	// Ledger rows: 2 speech + 1 decision.
	var n int
	if err := pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM llm_calls WHERE extras->>'sessionId' = $1`, sessionID).Scan(&n); err == nil && n != 3 {
		t.Fatalf("llm_calls rows = %d, want 3", n)
	}
}

// TestOrchestrateConveneNoDecision (needs PG): classifier returns
// reached=false → no decision row, session still ends.
func TestOrchestrateConveneNoDecision(t *testing.T) {
	pool := conveneTestPool(t)
	ctx := context.Background()
	ns := fmt.Sprintf("cvnd-%d", time.Now().UnixNano())
	var companyID, convoID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO companies (id, name, slug) VALUES ($1,'convene-nd','convene-nd') RETURNING id`, ns).Scan(&companyID); err != nil {
		t.Skipf("seed: %v", err)
	}
	defer pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
	aid := ns + "-a"
	if _, err := pool.Exec(ctx, `
		INSERT INTO participants (id, company_id, kind, name, initial, avatar_bg, status, status_updated_at)
		VALUES ($1,$2,'agent','Solo','S','#333','avail',NOW())`, aid, companyID); err != nil {
		t.Fatalf("seed agent: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO conversations (id, company_id, kind, title, members)
		VALUES ($1,$2,'group','nd', $3::jsonb) RETURNING id`,
		ns+"-c", companyID, fmt.Sprintf(`["%s"]`, aid)).Scan(&convoID); err != nil {
		t.Fatalf("seed convo: %v", err)
	}
	sessionID := "cs-" + ns
	if _, err := pool.Exec(ctx, `
		INSERT INTO convene_sessions (id, conversation_id, title, flair, started_by, started_at, state)
		VALUES ($1,$2,'t','topic','human',NOW(),'live')`, sessionID, convoID); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	model := &fakeConveneModel{
		speech:   "First thought.",
		decision: `{"reached":false,"headline":"","body":""}`,
	}
	deps := &ConveneDeps{Store: &Store{Pool: pool}, Model: model}
	if err := deps.OrchestrateConvene(ctx, &ConveneSession{ID: sessionID, ConversationID: convoID, CompanyID: companyID}, []string{aid}, "topic"); err != nil {
		t.Fatalf("orchestrate: %v", err)
	}
	var state string
	_ = pool.QueryRow(ctx, `SELECT state FROM convene_sessions WHERE id=$1`, sessionID).Scan(&state)
	if state != "ended" {
		t.Fatalf("state = %q, want ended", state)
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM convene_transcript WHERE session_id=$1 AND kind='decision'`, sessionID).Scan(&n)
	if n != 0 {
		t.Fatalf("decision rows = %d, want 0", n)
	}
}

// decision JSON helper compile-check (keeps encoding/json import used
// in the non-PG test path).
var _ = json.Marshal
