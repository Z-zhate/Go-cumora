package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

func TestAgentsCreateEditOffboardRehire(t *testing.T) {
	pool, _, ctx := testStack(t)
	_, companyID, _, token := seedRestFixture(t, pool, ctx)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM participants WHERE company_id=$1 AND kind='agent'`, companyID)
	})
	srv := &Server{Auth: &Store{Pool: pool}, Agent: &agent.Store{Pool: pool}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	auth := func(req *http.Request) {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("x-company-id", companyID)
	}
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/agents", bytes.NewBufferString(`{"name":"Field Scout","role":"research","systemPrompt":"You are a careful field researcher."}`))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var created map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()
	if resp.StatusCode != 201 {
		t.Fatalf("create: %d %#v", resp.StatusCode, created)
	}
	agentID, _ := created["id"].(string)
	if agentID == "" {
		t.Fatalf("missing id: %#v", created)
	}

	req, _ = http.NewRequest(http.MethodPut, ts.URL+"/agents/"+agentID, bytes.NewBufferString(`{"bio":"updated","model":null}`))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("update: %d", resp.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodDelete, ts.URL+"/agents/"+agentID, nil)
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("offboard: %d", resp.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/agents/"+agentID+"/rehire", nil)
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("rehire: %d", resp.StatusCode)
	}

	var departed *string
	if err := pool.QueryRow(ctx, `SELECT departed_at::text FROM participants WHERE id=$1 AND company_id=$2`, agentID, companyID).Scan(&departed); err != nil {
		t.Fatal(err)
	}
	if departed != nil {
		t.Fatalf("agent remained departed: %v", departed)
	}
}
