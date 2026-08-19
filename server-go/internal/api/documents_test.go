package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

func TestDocumentsListCreate(t *testing.T) {
	pool, r, ctx := testStack(t)
	userID, companyID, convoID, token := seedRestFixture(t, pool, ctx)

	srv := &Server{
		Auth:      &Store{Pool: pool},
		Agent:     &agent.Store{Pool: pool},
		Documents: &DocumentStore{Pool: pool},
		Redis:     r,
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	auth := func(req *http.Request) {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("x-company-id", companyID)
	}

	// Empty list first.
	req, _ := http.NewRequest("GET", ts.URL+"/documents", nil)
	auth(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var list struct {
		Documents []DocumentPayload `json:"documents"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&list)
	resp.Body.Close()
	if resp.StatusCode != 200 || len(list.Documents) != 0 {
		t.Fatalf("empty list: %d %d", resp.StatusCode, len(list.Documents))
	}

	// Create with conversation pin.
	req, _ = http.NewRequest("POST", ts.URL+"/documents", nil)
	req.Body = io.NopCloser(strings.NewReader(`{"title":"  Meeting notes  ","conversationId":"` + convoID + `"}`))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var doc DocumentPayload
	_ = json.NewDecoder(resp.Body).Decode(&doc)
	resp.Body.Close()
	if resp.StatusCode != 201 || doc.Title != "Meeting notes" || doc.ConversationID == nil || *doc.ConversationID != convoID {
		t.Fatalf("create: %d %+v", resp.StatusCode, doc)
	}
	if doc.CreatedBy != userID {
		t.Fatalf("createdBy: %q", doc.CreatedBy)
	}
	if doc.ID == "" || doc.CreatedAt == "" || doc.UpdatedAt == "" {
		t.Fatalf("shape: %+v", doc)
	}

	// List now returns it.
	req, _ = http.NewRequest("GET", ts.URL+"/documents", nil)
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = json.NewDecoder(resp.Body).Decode(&list)
	resp.Body.Close()
	if len(list.Documents) != 1 || list.Documents[0].ID != doc.ID {
		t.Fatalf("list after create: %+v", list.Documents)
	}

	// Untitled fallback.
	req, _ = http.NewRequest("POST", ts.URL+"/documents", nil)
	req.Body = io.NopCloser(strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var doc2 DocumentPayload
	_ = json.NewDecoder(resp.Body).Decode(&doc2)
	resp.Body.Close()
	if resp.StatusCode != 201 || doc2.Title != "Untitled" {
		t.Fatalf("untitled: %d %+v", resp.StatusCode, doc2)
	}

	// Cross-tenant conversation pin → 404.
	req, _ = http.NewRequest("POST", ts.URL+"/documents", nil)
	req.Body = io.NopCloser(strings.NewReader(`{"conversationId":"nope"}`))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("bad pin: %d", resp.StatusCode)
	}
}
