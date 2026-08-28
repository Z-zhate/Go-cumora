package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

// Card mutation + comments end-to-end over the HTTP surface.
func TestCardMutateAndComments(t *testing.T) {
	pool, r, ctx := testStack(t)
	_, companyID, _, token := seedRestFixture(t, pool, ctx)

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
	do := func(method, path, body string) (*http.Response, string) {
		var rd io.Reader
		if body != "" {
			rd = strings.NewReader(body)
		}
		req, _ := http.NewRequest(method, ts.URL+path, rd)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		auth(req)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(b)
	}

	// Board + mentioned participant + two columns.
	resp, body := do("POST", "/boards", `{"title":"B"}`)
	if resp.StatusCode != 200 {
		t.Fatalf("board: %d %s", resp.StatusCode, body)
	}
	var board struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(body), &board)
	var colA, colB string
	crows, _ := pool.Query(ctx, `SELECT id FROM board_columns WHERE board_id=$1 ORDER BY position ASC`, board.ID)
	i := 0
	for crows.Next() {
		if i == 0 {
			crows.Scan(&colA)
		} else if i == 1 {
			crows.Scan(&colB)
		}
		i++
	}
	crows.Close()
	mentioned := "agent-" + shortHex()
	if _, err := pool.Exec(ctx, `
		INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		VALUES ($1,$2,'agent','Maven','M','#123','avail') ON CONFLICT DO NOTHING`, mentioned, companyID); err != nil {
		t.Fatal(err)
	}

	// Create card.
	resp, body = do("POST", "/boards/"+board.ID+"/cards",
		fmt.Sprintf(`{"title":"T1","columnId":%q}`, colA))
	if resp.StatusCode != 200 {
		t.Fatalf("card: %d %s", resp.StatusCode, body)
	}
	var card CreatedCard
	_ = json.Unmarshal([]byte(body), &card)

	// PATCH: rename with mention + move to colB.
	resp, body = do("PATCH", "/boards/"+board.ID+"/cards/"+card.ID,
		fmt.Sprintf(`{"title":"T1 for @Maven","columnId":%q}`, colB))
	if resp.StatusCode != 200 {
		t.Fatalf("patch: %d %s", resp.StatusCode, body)
	}
	var patched struct {
		OK       bool     `json:"ok"`
		Mentions []string `json:"mentions"`
	}
	_ = json.Unmarshal([]byte(body), &patched)
	if !patched.OK || len(patched.Mentions) != 1 || patched.Mentions[0] != mentioned {
		t.Fatalf("patch out: %s", body)
	}
	// DB: column moved + mentions persisted.
	var col, title string
	var mentionsRaw []byte
	if err := pool.QueryRow(ctx, `SELECT column_id, title, mentions FROM board_cards WHERE id=$1`, card.ID).
		Scan(&col, &title, &mentionsRaw); err != nil {
		t.Fatal(err)
	}
	if col != colB || title != "T1 for @Maven" || !strings.Contains(string(mentionsRaw), mentioned) {
		t.Fatalf("db: col=%s title=%s mentions=%s", col, title, mentionsRaw)
	}

	// Empty patch → ok, no-op.
	resp, body = do("PATCH", "/boards/"+board.ID+"/cards/"+card.ID, `{}`)
	if resp.StatusCode != 200 || !strings.Contains(body, `"ok":true`) {
		t.Fatalf("empty patch: %d %s", resp.StatusCode, body)
	}

	// PATCH with foreign column → 404.
	resp, _ = do("PATCH", "/boards/"+board.ID+"/cards/"+card.ID, `{"columnId":"nope"}`)
	if resp.StatusCode != 404 {
		t.Fatalf("foreign col: %d", resp.StatusCode)
	}

	// Comments: create two, list ordered.
	resp, body = do("POST", "/boards/"+board.ID+"/cards/"+card.ID+"/comments", `{"body":"first"}`)
	if resp.StatusCode != 200 {
		t.Fatalf("comment: %d %s", resp.StatusCode, body)
	}
	var c1 struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(body), &c1)
	resp, body = do("POST", "/boards/"+board.ID+"/cards/"+card.ID+"/comments", `{"body":"second @Maven"}`)
	if resp.StatusCode != 200 {
		t.Fatalf("comment2: %d %s", resp.StatusCode, body)
	}
	var c2 struct {
		ID       string   `json:"id"`
		Mentions []string `json:"mentions"`
	}
	_ = json.Unmarshal([]byte(body), &c2)
	if len(c2.Mentions) != 1 || c2.Mentions[0] != mentioned {
		t.Fatalf("comment mentions: %s", body)
	}

	resp, body = do("GET", "/boards/"+board.ID+"/cards/"+card.ID+"/comments", "")
	if resp.StatusCode != 200 {
		t.Fatalf("list comments: %d", resp.StatusCode)
	}
	var comments []CommentRow
	_ = json.Unmarshal([]byte(body), &comments)
	if len(comments) != 2 || comments[0].Body != "first" || comments[0].Mentions == nil {
		t.Fatalf("comments: %s", body)
	}

	// Empty body → 400.
	resp, _ = do("POST", "/boards/"+board.ID+"/cards/"+card.ID+"/comments", `{"body":"  "}`)
	if resp.StatusCode != 400 {
		t.Fatalf("empty comment: %d", resp.StatusCode)
	}

	// Author-only delete: a different company member cannot delete.
	outsider := "user-" + shortHex()
	if _, err := pool.Exec(ctx, `
		INSERT INTO users (id, email, display_name) VALUES ($1,$2,'Outsider')`,
		outsider, outsider+"@poc.test"); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, outsider)
	if _, err := pool.Exec(ctx, `
		INSERT INTO company_members (company_id, user_id, role) VALUES ($1,$2,'member') ON CONFLICT DO NOTHING`,
		companyID, outsider); err != nil {
		t.Fatal(err)
	}
	tok2 := "tok2-" + shortHex()
	if _, err := pool.Exec(ctx, `
		INSERT INTO sessions (token_hash, user_id, expires_at, last_used_at)
		VALUES ($1,$2,NOW() + INTERVAL '7 days',NOW())`, HashToken(tok2), outsider); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, outsider)
	req2, _ := http.NewRequest("DELETE", ts.URL+"/boards/"+board.ID+"/cards/"+card.ID+"/comments/"+c1.ID, nil)
	req2.Header.Set("Authorization", "Bearer "+tok2)
	req2.Header.Set("x-company-id", companyID)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != 404 {
		t.Fatalf("author-gate: %d", resp2.StatusCode)
	}
	// Author deletes own.
	resp, body = do("DELETE", "/boards/"+board.ID+"/cards/"+card.ID+"/comments/"+c1.ID, "")
	if resp.StatusCode != 200 {
		t.Fatalf("delete comment: %d %s", resp.StatusCode, body)
	}

	// Card delete → comments cascade, 404 on second delete.
	resp, body = do("DELETE", "/boards/"+board.ID+"/cards/"+card.ID, "")
	if resp.StatusCode != 200 {
		t.Fatalf("delete card: %d %s", resp.StatusCode, body)
	}
	resp, _ = do("DELETE", "/boards/"+board.ID+"/cards/"+card.ID, "")
	if resp.StatusCode != 404 {
		t.Fatalf("double delete: %d", resp.StatusCode)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM board_card_comments WHERE card_id=$1`, card.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("comments not cascaded: %d", n)
	}
}
