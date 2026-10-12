package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
	"github.com/jackc/pgx/v5/pgxpool"
)

// End-to-end /runtime test against the real DB: token → inbox → runs →
// llm-calls. URL shape validated; poc-test-* data cleaned up.
func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("MIGRATE_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://root:root@192.168.10.241:5432/cumora_poc?sslmode=disable"
	}
	if !strings.HasPrefix(dsn, "postgres://") && !strings.HasPrefix(dsn, "postgresql://") {
		t.Fatalf("refusing non-postgres URL shape: %q", dsn)
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("pgxpool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func TestRuntimeEndpoints(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID, agentID, convoID := "c-"+ns, "agent-"+ns, "convo-"+ns

	seeds := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO companies (id, name, slug) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, []any{companyID, "Poc", companyID}},
		{`INSERT INTO participants (id, company_id, kind, name, initial, avatar_bg, status)
		  VALUES ($1,$2,'agent','Poc Agent','P','#f00','avail') ON CONFLICT DO NOTHING`, []any{agentID, companyID}},
		// The human is listed in members and authors the seeded message, so it
		// needs a participants row before the conversation insert (the members
		// projection trigger FKs participants(id, company_id)).
		{`INSERT INTO participants (id, company_id, kind, name, initial, avatar_bg, status)
		  VALUES ($1,$2,'human','Poc Human','H','#00f','avail') ON CONFLICT DO NOTHING`, []any{"human-" + ns, companyID}},
		{`INSERT INTO conversations (id, kind, title, members, company_id) VALUES ($1,'direct','poc',$2::jsonb,$3)`,
			[]any{convoID, fmt.Sprintf(`["%s","%s"]`, agentID, "human-"+ns), companyID}},
		{`INSERT INTO conversation_counters (conversation_id, next_sequence) VALUES ($1, 2)`, []any{convoID}},
		{`INSERT INTO messages (id, conversation_id, author_id, kind, body, sequence, company_id)
		  VALUES ($1,$2,$3,'text','hello',1,$4)`, []any{"m-" + ns, convoID, "human-" + ns, companyID}},
	}
	for _, s := range seeds {
		if _, err := pool.Exec(ctx, s.q, s.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM agent_runs WHERE company_id=$1`,
			`DELETE FROM llm_calls WHERE company_id=$1`,
			`DELETE FROM conversations WHERE company_id=$1`,
			`DELETE FROM participants WHERE company_id=$1`,
			`DELETE FROM companies WHERE id=$1`,
		} {
			_, _ = pool.Exec(ctx, q, companyID)
		}
	})

	store := &agent.Store{Pool: pool}
	ledger := &agent.Ledger{Pool: pool}
	srv := &Server{
		Secret: "poc-test-secret",
		Store:  &StoreAdapter{Store: store},
		Ledger: &LedgerAdapter{Ledger: ledger},
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	tok, _ := SignAgentToken("poc-test-secret", agentID, companyID, time.Hour)
	auth := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok) }

	// Missing token → 401.
	resp, err := http.Get(ts.URL + "/runtime/inbox")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("no-token status = %d, want 401", resp.StatusCode)
	}

	// Inbox.
	req, _ := http.NewRequest("GET", ts.URL+"/runtime/inbox?conversationId="+convoID, nil)
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("inbox status %d: %s", resp.StatusCode, body)
	}
	var inbox struct {
		Rows []map[string]any `json:"rows"`
	}
	if err := json.Unmarshal(body, &inbox); err != nil {
		t.Fatal(err)
	}
	if len(inbox.Rows) != 1 || inbox.Rows[0]["sequence"] != float64(1) {
		t.Fatalf("inbox mismatch: %s", body)
	}

	// Create run.
	runBody := fmt.Sprintf(`{"conversationId":"%s"}`, convoID)
	req, _ = http.NewRequest("POST", ts.URL+"/runtime/runs", bytes.NewBufferString(runBody))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("runs status %d: %s", resp.StatusCode, body)
	}
	var runResp struct {
		RunID string `json:"runId"`
	}
	if err := json.Unmarshal(body, &runResp); err != nil || runResp.RunID == "" {
		t.Fatalf("runs body: %s", body)
	}

	// llm-calls (BYOA daemon shape).
	llmBody := fmt.Sprintf(`{"runId":"%s","conversationId":"%s","purpose":"agent-turn",
		"source":"local","model":"poc-model","status":"ok","latencyMs":42,
		"usage":{"inputTokens":11,"outputTokens":6,"reasoningTokens":2}}`, runResp.RunID, convoID)
	req, _ = http.NewRequest("POST", ts.URL+"/runtime/llm-calls", bytes.NewBufferString(llmBody))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("llm-calls status %d: %s", resp.StatusCode, body)
	}

	// Verify the ledger row landed with claims-derived identity.
	var purpose, source, status string
	var inTok, reas int
	err = pool.QueryRow(ctx,
		`SELECT purpose, source, status, input_tokens, reasoning_tokens FROM llm_calls
		  WHERE company_id=$1 AND agent_id=$2 AND run_id=$3`,
		companyID, agentID, runResp.RunID).Scan(&purpose, &source, &status, &inTok, &reas)
	if err != nil {
		t.Fatalf("ledger row: %v", err)
	}
	if purpose != "agent-turn" || source != "local" || status != "ok" || inTok != 11 || reas != 2 {
		t.Fatalf("ledger row mismatch: purpose=%s source=%s status=%s in=%d reas=%d",
			purpose, source, status, inTok, reas)
	}
	t.Log("runtime OK: JWT → inbox → runs → llm-calls (identity from claims)")
}
