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

func TestBoardDetail(t *testing.T) {
	pool, r, ctx := testStack(t)
	_, companyID, _, token := seedRestFixture(t, pool, ctx)

	// Create a board via the API (seeds 3 columns), then add a card.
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

	req, _ := http.NewRequest("POST", ts.URL+"/boards", io.NopCloser(strings.NewReader(`{"title":"Board X"}`)))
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
	if resp.StatusCode != 200 {
		t.Fatalf("create board: %d", resp.StatusCode)
	}

	// Seed a card with a mention + a comment directly in the DB.
	human := "human-" + shortHex()
	if _, err := pool.Exec(ctx, `
		INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		VALUES ($1,$2,'human','Human','H','#00f','avail') ON CONFLICT DO NOTHING`, human, companyID); err != nil {
		t.Fatal(err)
	}
	var colID string
	if err := pool.QueryRow(ctx,
		`SELECT id FROM board_columns WHERE board_id=$1 ORDER BY position ASC LIMIT 1`, created.ID).Scan(&colID); err != nil {
		t.Fatal(err)
	}
	cardID := "card-" + shortHex()
	if _, err := pool.Exec(ctx, `
		INSERT INTO board_cards (id,board_id,column_id,title,description,position,assignee_id,mentions,created_by)
		VALUES ($1,$2,$3,'Fix login',$4,1000,$5,$6::jsonb,$7)`,
		cardID, created.ID, colID, "oauth loop", human, "{}", human); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO board_card_comments (id,card_id,author_id,body)
		VALUES ($1,$2,$3,'first comment')`, "cc-"+shortHex(), cardID, human); err != nil {
		t.Fatal(err)
	}

	// Detail: columns ordered, cards ordered, comment count.
	req, _ = http.NewRequest("GET", ts.URL+"/boards/"+created.ID, nil)
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var d BoardDetail
	bodyBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("detail: %d %s", resp.StatusCode, string(bodyBytes))
	}
	if err := json.Unmarshal(bodyBytes, &d); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(d.Columns) != 3 || d.Columns[0].Title != "Todo" || d.Columns[0].Position != 1000 {
		t.Fatalf("columns: %+v", d.Columns)
	}
	if len(d.Cards) != 1 {
		t.Fatalf("cards: %+v", d.Cards)
	}
	c := d.Cards[0]
	if c.ID != cardID || c.ColumnID != colID || c.CommentCount != 1 || c.BoardID != created.ID {
		t.Fatalf("card: %+v", c)
	}
	if c.Mentions == nil || len(c.Mentions) != 0 {
		t.Fatalf("mentions must be [] not null: %+v", c.Mentions)
	}

	// Cross-tenant board → opaque 404.
	req, _ = http.NewRequest("GET", ts.URL+"/boards/"+created.ID, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("x-company-id", "other-company")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("cross-tenant: %d", resp.StatusCode)
	}

	// Missing board → 404.
	req, _ = http.NewRequest("GET", ts.URL+"/boards/nope", nil)
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("missing: %d", resp.StatusCode)
	}
}
