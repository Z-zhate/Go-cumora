package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

func TestAgentObservabilityRunsAndEvents(t *testing.T) {
	pool, _, ctx := testStack(t)
	_, companyID, _, token := seedRestFixture(t, pool, ctx)
	agentID := "obs-agent-" + companyID
	runID := "obs-run-" + companyID
	if _, err := pool.Exec(ctx, `INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status) VALUES ($1,$2,'agent','Observer','O','#0af','resting')`, agentID, companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO agent_runs (id,agent_id,company_id,status,stage,summary) VALUES ($1,$2,$3,'running','thinking','working')`, runID, agentID, companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO agent_events (id,run_id,agent_id,company_id,kind,level,title,data) VALUES ($1,$2,$3,$4,'stage','info','started','{}')`, "obs-event-"+companyID, runID, agentID, companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM agent_runs WHERE id=$1`, runID)
		_, _ = pool.Exec(ctx, `DELETE FROM participants WHERE id=$1 AND company_id=$2`, agentID, companyID)
	})
	srv := &Server{Auth: &Store{Pool: pool}, Agent: &agent.Store{Pool: pool}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	auth := func(req *http.Request) {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("x-company-id", companyID)
	}
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/agents/observability/runs?agentId="+agentID, nil)
	auth(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var runs []map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&runs)
	resp.Body.Close()
	if resp.StatusCode != 200 || len(runs) != 1 || runs[0]["id"] != runID {
		t.Fatalf("runs: %d %#v", resp.StatusCode, runs)
	}
	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/agents/observability/runs/"+runID+"/events", nil)
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var events []map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&events)
	resp.Body.Close()
	if resp.StatusCode != 200 || len(events) != 1 || events[0]["runId"] != runID {
		t.Fatalf("events: %d %#v", resp.StatusCode, events)
	}
}
