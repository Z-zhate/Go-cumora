package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

func TestConversationsList(t *testing.T) {
	pool, r, ctx := testStack(t)
	_, companyID, convoID, token := seedRestFixture(t, pool, ctx)

	// Seed a second member + a last message for the preview.
	human := "human-" + shortHex()
	if _, err := pool.Exec(ctx, `
		INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		VALUES ($1,$2,'human','Peer','P','#0f0','avail') ON CONFLICT DO NOTHING`, human, companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO messages (id,conversation_id,author_id,kind,body,sequence,company_id)
		VALUES ($1,$2,$3,'text','latest preview',1,$4)`,
		"m-"+shortHex(), convoID, human, companyID); err != nil {
		t.Fatal(err)
	}

	srv := &Server{
		Auth:   &Store{Pool: pool},
		Agent:  &agent.Store{Pool: pool},
		Convos: &ConversationStore{Pool: pool},
		Redis:  r,
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	req, _ := http.NewRequest("GET", ts.URL+"/conversations", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("x-company-id", companyID)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var rows []ConversationRow
	_ = json.NewDecoder(resp.Body).Decode(&rows)
	resp.Body.Close()
	if resp.StatusCode != 200 || len(rows) != 1 {
		t.Fatalf("list: %d %d rows", resp.StatusCode, len(rows))
	}
	r0 := rows[0]
	if r0.ID != convoID || r0.Kind != "group" {
		t.Fatalf("row: %+v", r0)
	}
	// Last-message preview populated with the peer's message.
	if r0.LastMessage == nil || r0.LastMessage.Body != "latest preview" {
		t.Fatalf("preview: %+v", r0.LastMessage)
	}
	// Unread count: 1 peer message after the read cursor (never read).
	if r0.UnreadCount != 1 {
		t.Fatalf("unread: %d", r0.UnreadCount)
	}
	// Membership scoping: a non-member user sees nothing.
	outsider := "outsider-" + shortHex()
	if _, err := pool.Exec(ctx, `
		INSERT INTO users (id, email, display_name) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`,
		outsider, outsider+"@poc.test", "Outsider"); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, outsider)
	tok2 := "tok2-" + shortHex()
	if _, err := pool.Exec(ctx, `
		INSERT INTO sessions (token_hash, user_id, expires_at, last_used_at)
		VALUES ($1,$2,NOW() + INTERVAL '7 days',NOW())`, HashToken(tok2), outsider); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, outsider)
	req, _ = http.NewRequest("GET", ts.URL+"/conversations", nil)
	req.Header.Set("Authorization", "Bearer "+tok2)
	req.Header.Set("x-company-id", companyID)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var rows2 []ConversationRow
	_ = json.NewDecoder(resp.Body).Decode(&rows2)
	resp.Body.Close()
	if len(rows2) != 0 {
		t.Fatalf("non-member sees %d conversations", len(rows2))
	}
}

