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

func TestBoardsListCreate(t *testing.T) {
	pool, r, ctx := testStack(t)
	_, companyID, _, token := seedRestFixture(t, pool, ctx)

	sub := r.Subscribe(ctx, "cumora:boards")
	defer sub.Close()

	srv := &Server{
		Auth:   &Store{Pool: pool},
		Agent:  &agent.Store{Pool: pool},
		Boards: &BoardStore{Pool: pool, Redis: r},
		Redis:  r,
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	auth := func(req *http.Request) {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("x-company-id", companyID)
	}

	// Create.
	req, _ := http.NewRequest("POST", ts.URL+"/boards", io.NopCloser(strings.NewReader(`{"title":"  Sprint 42  ","description":"ship it"}`)))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()
	if resp.StatusCode != 200 || created.ID == "" {
		t.Fatalf("create: %d %+v", resp.StatusCode, created)
	}

	// Default columns seeded.
	var cols int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM board_columns WHERE board_id=$1`, created.ID).Scan(&cols); err != nil {
		t.Fatal(err)
	}
	if cols != 3 {
		t.Fatalf("columns: %d", cols)
	}

	// board.created event published. Other board.cli events (card.created,
	// card.comment.created from concurrent tests sharing the channel) may
	// arrive first — drain until we see the one this test created.
	var sawCreated bool
	for range 20 {
		msg, err := sub.ReceiveMessage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(msg.Payload, `"kind":"board.created"`) && strings.Contains(msg.Payload, created.ID) {
			sawCreated = true
			break
		}
	}
	if !sawCreated {
		t.Fatalf("board.created event for %s never arrived", created.ID)
	}

	// List returns it trimmed.
	req, _ = http.NewRequest("GET", ts.URL+"/boards", nil)
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var rows []BoardRow
	_ = json.NewDecoder(resp.Body).Decode(&rows)
	resp.Body.Close()
	if len(rows) != 1 || rows[0].Title != "Sprint 42" || rows[0].ID != created.ID {
		t.Fatalf("list: %+v", rows)
	}
	if rows[0].Description == nil || *rows[0].Description != "ship it" {
		t.Fatalf("desc: %+v", rows[0].Description)
	}

	// Empty title → 400.
	req, _ = http.NewRequest("POST", ts.URL+"/boards", io.NopCloser(strings.NewReader(`{"title":"  "}`)))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("empty title: %d", resp.StatusCode)
	}
}
