package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

// TestAgentRunDetailComposesRunEventsAndLLMUsage verifies the new
// /agents/observability/runs/:id endpoint composes a single run view:
// agent_runs row, recent agent_events, and aggregated llm_calls by
// purpose/model. The path used to be 404; it now composes the data
// the devtools UI needs to drill down from the runs list.
func TestAgentRunDetailComposesRunEventsAndLLMUsage(t *testing.T) {
	pool, _, ctx := testStack(t)
	_, companyID, _, token := seedRestFixture(t, pool, ctx)

	// Agent participant.
	agentID := "ar-detail-" + companyID
	if _, err := pool.Exec(ctx,
		`INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		 VALUES ($1,$2,'agent','Detail','D','#0af','resting')`,
		agentID, companyID); err != nil {
		t.Fatal(err)
	}
	runID := "rn-detail-" + companyID
	if _, err := pool.Exec(ctx, `
		INSERT INTO agent_runs (id, agent_id, company_id, status, stage, started_at, updated_at,
		                        finished_at, summary, inbox_count, tool_call_count, token_count, fingerprint)
		 VALUES ($1,$2,$3,'completed','idle',NOW()-INTERVAL '5 minutes',NOW()-INTERVAL '4 minutes',
		         NOW()-INTERVAL '4 minutes','did a thing',3,2,1500,'fp-1')`,
		runID, agentID, companyID); err != nil {
		t.Fatal(err)
	}
	// Two events for the run.
	for i, kind := range []string{"turn.completed", "tool.completed"} {
		if _, err := pool.Exec(ctx, `
			INSERT INTO agent_events (id, run_id, company_id, agent_id, kind, title, data, created_at)
			 VALUES ($1,$2,$3,$4,$5,$6,'{}'::jsonb,NOW()-$7::interval)`,
			"ev-"+companyID+"-"+string(rune('a'+i)), runID, companyID, agentID, kind, "title-"+kind, "1 minute"); err != nil {
			t.Fatal(err)
		}
	}
	// Two llm_calls rows for the run; one purpose / one for each model.
	llmRows := []struct{ purpose, model string }{
		{"agent-turn", "gpt-5.5"},
		{"inbox-triage", "gpt-5.4-mini"},
	}
	for i, l := range llmRows {
		if _, err := pool.Exec(ctx, `
			INSERT INTO llm_calls (id, run_id, company_id, agent_id, purpose, model, source,
			                       input_tokens, output_tokens, reasoning_tokens, cost_usd, latency_ms, status, created_at)
			 VALUES ($1,$2,$3,$4,$5,$6,'openai',1000,500,0,0.02,800,'ok',NOW()-$7::interval)`,
			"llm-"+companyID+"-"+string(rune('a'+i)), runID, companyID, agentID, l.purpose, l.model, "1 minute"); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM llm_calls WHERE run_id=$1`, runID)
		_, _ = pool.Exec(ctx, `DELETE FROM agent_events WHERE run_id=$1`, runID)
		_, _ = pool.Exec(ctx, `DELETE FROM agent_runs WHERE id=$1`, runID)
		_, _ = pool.Exec(ctx, `DELETE FROM participants WHERE id=$1 AND company_id=$2`, agentID, companyID)
	})

	// Devtools requires owner-admin OR x-cgpool-dev-mode=1.
	srv := &Server{Auth: &Store{Pool: pool}, Agent: &agent.Store{Pool: pool}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/agents/observability/runs/"+runID, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("x-company-id", companyID)
	req.Header.Set("x-cgpool-dev-mode", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("detail: %d", resp.StatusCode)
	}
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if id, _ := out["id"].(string); id != runID {
		t.Fatalf("id = %v, want %s", out["id"], runID)
	}
	if status, _ := out["status"].(string); status != "completed" {
		t.Fatalf("status = %v, want completed", out["status"])
	}
	events, _ := out["events"].([]any)
	if len(events) != 2 {
		t.Fatalf("events = %d, want 2", len(events))
	}
	llmCalls, _ := out["llmCalls"].([]any)
	if len(llmCalls) != 2 {
		t.Fatalf("llmCalls = %d, want 2", len(llmCalls))
	}
	// Events must be oldest-first; first event in our insert was
	// 'turn.completed', second 'tool.completed'.
	first := events[0].(map[string]any)
	if first["kind"] != "turn.completed" {
		t.Fatalf("first event kind = %v, want turn.completed", first["kind"])
	}
	// llmCalls are sorted by cost_usd DESC; both rows have equal cost so
	// we just assert both purposes are present.
	purposes := map[string]bool{}
	for _, row := range llmCalls {
		purposes[row.(map[string]any)["purpose"].(string)] = true
	}
	if !purposes["agent-turn"] || !purposes["inbox-triage"] {
		t.Fatalf("llm purposes = %+v, want both", purposes)
	}

	// 404 on a missing run.
	postBody := bytes.NewBufferString(`{}`)
	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/agents/observability/runs/does-not-exist", postBody)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("x-company-id", companyID)
	req.Header.Set("x-cgpool-dev-mode", "1")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("missing run: %d, want 404", resp.StatusCode)
	}
}
