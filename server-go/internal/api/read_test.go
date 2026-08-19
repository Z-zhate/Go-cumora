package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

func TestMarkRead(t *testing.T) {
	pool, r, ctx := testStack(t)
	userID, companyID, convoID, token := seedRestFixture(t, pool, ctx)

	srv := &Server{
		Auth:   &Store{Pool: pool},
		Agent:  &agent.Store{Pool: pool},
		Convos: &ConversationStore{Pool: pool},
		Redis:  r,
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	post := func(tok string) int {
		req, _ := http.NewRequest("POST", ts.URL+"/conversations/"+convoID+"/read", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("x-company-id", companyID)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	if code := post(token); code != 200 {
		t.Fatalf("mark read: %d", code)
	}

	// Row exists and advances on re-read.
	var before string
	if err := pool.QueryRow(ctx,
		`SELECT last_read_at::text FROM conversation_reads WHERE user_id=$1 AND conversation_id=$2`,
		userID, convoID).Scan(&before); err != nil {
		t.Fatalf("read row missing: %v", err)
	}
	if code := post(token); code != 200 {
		t.Fatalf("re-read: %d", code)
	}
	var after string
	if err := pool.QueryRow(ctx,
		`SELECT last_read_at::text FROM conversation_reads WHERE user_id=$1 AND conversation_id=$2`,
		userID, convoID).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if before > after {
		t.Fatalf("last_read_at regressed: %s -> %s", before, after)
	}

	// Company member but not conversation member → opaque 404.
	other := "user-" + shortHex()
	if _, err := pool.Exec(ctx, `
		INSERT INTO users (id, email, display_name) VALUES ($1,$2,'Other')`,
		other, other+"@poc.test"); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, other)
	if _, err := pool.Exec(ctx, `
		INSERT INTO company_members (company_id, user_id, role) VALUES ($1,$2,'member') ON CONFLICT DO NOTHING`,
		companyID, other); err != nil {
		t.Fatal(err)
	}
	tok2 := "tok5-" + shortHex()
	if _, err := pool.Exec(ctx, `
		INSERT INTO sessions (token_hash, user_id, expires_at, last_used_at)
		VALUES ($1,$2,NOW() + INTERVAL '7 days',NOW())`, HashToken(tok2), other); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, other)
	if code := post(tok2); code != 404 {
		t.Fatalf("non-member read: %d", code)
	}
	var n int
	if err := pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM conversation_reads WHERE user_id=$1`, other).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("phantom read row written: %d", n)
	}
}
