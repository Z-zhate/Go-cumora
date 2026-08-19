package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

func TestConveneStartAndGetMembershipGate(t *testing.T) {
	pool, _, ctx := testStack(t)
	userID, companyID, convoID, token := seedRestFixture(t, pool, ctx)
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM convene_sessions WHERE conversation_id=$1`, convoID) })
	srv := &Server{Auth: &Store{Pool: pool}, Agent: &agent.Store{Pool: pool}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	auth := func(req *http.Request) {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("x-company-id", companyID)
	}
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/conversations/"+convoID+"/convene", bytes.NewBufferString(`{"topic":"planning"}`))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var started map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&started)
	resp.Body.Close()
	if resp.StatusCode != 200 || started["state"] != "live" || started["startedBy"] != userID {
		t.Fatalf("start: %d %#v", resp.StatusCode, started)
	}

	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/conversations/"+convoID+"/convene", nil)
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var active map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&active)
	resp.Body.Close()
	if resp.StatusCode != 200 || active["id"] != started["id"] {
		t.Fatalf("get active: %d %#v", resp.StatusCode, active)
	}
}
