package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
	"github.com/cuczhangyi/go-cumora/server-go/internal/infra"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

func testStack(t *testing.T) (*pgxpool.Pool, *infra.Redis, context.Context) {
	t.Helper()
	ctx := context.Background()
	dsn := os.Getenv("MIGRATE_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://root:root@192.168.10.241:5432/cumora_poc?sslmode=disable"
	}
	if !strings.HasPrefix(dsn, "postgres://") && !strings.HasPrefix(dsn, "postgresql://") {
		t.Fatalf("refusing non-postgres URL shape: %q", dsn)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	redisURL := os.Getenv("REDIS_URL")
	if redisURL == "" {
		redisURL = "redis://:redis6379@192.168.10.241:6379/0"
	}
	ropts, err := redis.ParseURL(redisURL)
	if err != nil {
		t.Fatal(err)
	}
	r := infra.New(ropts)
	t.Cleanup(func() { r.Close() })
	return pool, r, ctx
}

func seedRestFixture(t *testing.T, pool *pgxpool.Pool, ctx context.Context) (userID, companyID, convoID, token string) {
	t.Helper()
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID = "c-" + ns
	userID = "user-" + ns
	convoID = "convo-" + ns
	token = "tok-" + ns
	if _, err := pool.Exec(ctx, `
		INSERT INTO companies (id,name,slug) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`,
		companyID, "Poc", companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO users (id, email, display_name) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`,
		userID, userID+"@poc.test", "Poc User"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO company_members (company_id, user_id, role) VALUES ($1,$2,'owner') ON CONFLICT DO NOTHING`,
		companyID, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO sessions (token_hash, user_id, expires_at, last_used_at)
		VALUES ($1,$2,NOW() + INTERVAL '7 days',NOW())`, HashToken(token), userID); err != nil {
		t.Fatal(err)
	}
	human := "human-" + ns
	if _, err := pool.Exec(ctx, `
		INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		VALUES ($1,$2,'human','Human','H','#00f','avail') ON CONFLICT DO NOTHING`, human, companyID); err != nil {
		t.Fatal(err)
	}
	// The caller's own human participant row (roster needs it).
	if _, err := pool.Exec(ctx, `
		INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		VALUES ($1,$2,'human','Me','M','#00c','avail') ON CONFLICT DO NOTHING`, userID, companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO conversations (id,kind,title,members,company_id) VALUES ($1,'group','poc',$2::jsonb,$3)`,
		convoID, fmt.Sprintf(`["%s","%s"]`, userID, human), companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO conversation_counters (conversation_id,next_sequence) VALUES ($1,1)`, convoID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM company_members WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM conversations WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
	})
	return userID, companyID, convoID, token
}

func TestRestMessageSend(t *testing.T) {
	pool, r, ctx := testStack(t)
	userID, companyID, convoID, token := seedRestFixture(t, pool, ctx)

	srv := &Server{
		Auth:  &Store{Pool: pool},
		Agent: &agent.Store{Pool: pool},
		Redis: r,
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	auth := func(req *http.Request) {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("x-company-id", companyID)
	}

	// /me.
	req, _ := http.NewRequest("GET", ts.URL+"/me", nil)
	auth(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var me UserRow
	_ = json.NewDecoder(resp.Body).Decode(&me)
	resp.Body.Close()
	if resp.StatusCode != 200 || me.ID != userID {
		t.Fatalf("me: %d %+v", resp.StatusCode, me)
	}

	// POST message.
	body := fmt.Sprintf(`{"body":"hello from rest"}`)
	req, _ = http.NewRequest("POST", ts.URL+"/conversations/"+convoID+"/messages", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var sent struct {
		ID       string `json:"id"`
		Sequence int64  `json:"sequence"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&sent)
	resp.Body.Close()
	if resp.StatusCode != 202 || sent.Sequence != 1 {
		t.Fatalf("send: %d %+v", resp.StatusCode, sent)
	}

	// Empty message → 400.
	req, _ = http.NewRequest("POST", ts.URL+"/conversations/"+convoID+"/messages", bytes.NewBufferString(`{"body":"  "}`))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("empty: %d", resp.StatusCode)
	}

	// No token → 401.
	req, _ = http.NewRequest("GET", ts.URL+"/me", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("no token: %d", resp.StatusCode)
	}

	// Wrong tenant on the message endpoint → 403.
	req, _ = http.NewRequest("POST", ts.URL+"/conversations/"+convoID+"/messages", bytes.NewBufferString(`{"body":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("x-company-id", "other-company")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("wrong tenant: %d", resp.StatusCode)
	}
}
