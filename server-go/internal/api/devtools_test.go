package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

func TestDevtoolsCapabilitiesAndWorkspace(t *testing.T) {
	pool, _, ctx := testStack(t)
	userID, companyID, _, token := seedRestFixture(t, pool, ctx)
	agentID := "agent-devtools-" + companyID
	if _, err := pool.Exec(ctx, `
		INSERT INTO participants (id, company_id, kind, name, role, initial, avatar_bg, status)
		VALUES ($1, $2, 'agent', 'Nova', 'writer', 'N', '#abc', 'resting')`, agentID, companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO agent_workspace (agent_id, path, body, company_id, updated_at)
		VALUES ($1, 'notes/todo.md', $2, $3, NOW())`, agentID, "one\ntwo\nthree", companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM agent_workspace WHERE agent_id = $1`, agentID)
		_, _ = pool.Exec(ctx, `DELETE FROM participants WHERE id = $1 AND company_id = $2`, agentID, companyID)
	})

	srv := &Server{Auth: &Store{Pool: pool}, Agent: &agent.Store{Pool: pool}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	auth := func(req *http.Request) {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("x-company-id", companyID)
	}

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/devtools/capabilities", nil)
	auth(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var caps map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&caps)
	resp.Body.Close()
	if resp.StatusCode != 200 || caps["enabled"] != true || caps["localDev"] != true || caps["role"] != "owner" {
		t.Fatalf("capabilities: %d %#v", resp.StatusCode, caps)
	}

	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/devtools/agent-workspace?agentId="+agentID, nil)
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&rows)
	resp.Body.Close()
	if resp.StatusCode != 200 || len(rows) != 1 || rows[0]["path"] != "notes/todo.md" || rows[0]["lineCount"].(float64) != 3 {
		t.Fatalf("workspace list: %d %#v", resp.StatusCode, rows)
	}

	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/devtools/agent-workspace/file?agentId="+agentID+"&path=notes/todo.md", nil)
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var file map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&file)
	resp.Body.Close()
	if resp.StatusCode != 200 || file["body"] != "one\ntwo\nthree" || file["size"].(float64) < 3 {
		t.Fatalf("workspace file: %d %#v", resp.StatusCode, file)
	}

	_ = userID
}

func TestDevtoolsProductionHeaderGate(t *testing.T) {
	t.Setenv("NODE_ENV", "production")
	pool, _, ctx := testStack(t)
	agentID := "agent-gated"
	_, companyID, _, token := seedRestFixture(t, pool, ctx)
	if _, err := pool.Exec(ctx, `
		INSERT INTO participants (id, company_id, kind, name, role, initial, avatar_bg, status)
		VALUES ($1, $2, 'agent', 'Gate', 'writer', 'G', '#ddd', 'resting') ON CONFLICT DO NOTHING`, agentID, companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM participants WHERE id = $1 AND company_id = $2`, agentID, companyID)
	})

	srv := &Server{Auth: &Store{Pool: pool}, Agent: &agent.Store{Pool: pool}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	auth := func(req *http.Request, header bool) {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("x-company-id", companyID)
		if header {
			req.Header.Set("x-cumora-dev-mode", "1")
		}
	}

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/devtools/capabilities", nil)
	auth(req, false)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var caps map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&caps)
	resp.Body.Close()
	if resp.StatusCode != 200 || caps["enabled"] != false || caps["canEnable"] != true || caps["localDev"] != false {
		t.Fatalf("production capabilities: %d %#v", resp.StatusCode, caps)
	}

	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/devtools/agent-workspace?agentId="+agentID, nil)
	auth(req, false)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("workspace without header must 403, got %d", resp.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/devtools/agent-workspace?agentId="+agentID, nil)
	auth(req, true)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("workspace with header must 200, got %d", resp.StatusCode)
	}
}
