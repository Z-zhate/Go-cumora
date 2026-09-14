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

func TestConversationCreateAndTopic(t *testing.T) {
	pool, r, ctx := testStack(t)
	userID, companyID, _, token := seedRestFixture(t, pool, ctx)

	// A second participant to group with.
	peer := "peer-" + shortHex()
	if _, err := pool.Exec(ctx, `
		INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		VALUES ($1,$2,'human','Peer','P','#0f0','avail') ON CONFLICT DO NOTHING`, peer, companyID); err != nil {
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

	auth := func(req *http.Request) {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("x-company-id", companyID)
	}

	// Create group: caller auto-included even though not in members list.
	req, _ := http.NewRequest("POST", ts.URL+"/conversations",
		io.NopCloser(strings.NewReader(`{"title":"Proj room","members":["`+peer+`"]}`)))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 201 {
		t.Fatalf("create: %d %s", resp.StatusCode, string(body))
	}
	var convo CreatedConversation
	_ = json.Unmarshal(body, &convo)
	if len(convo.Members) != 2 {
		t.Fatalf("members: %s", string(body))
	}
	hasCaller, hasPeer := false, false
	for _, m := range convo.Members {
		if m == userID {
			hasCaller = true
		}
		if m == peer {
			hasPeer = true
		}
	}
	if !hasCaller || !hasPeer {
		t.Fatalf("member set: %v", convo.Members)
	}
	// Counter row seeded (send path depends on it).
	var next int
	if err := pool.QueryRow(ctx,
		`SELECT next_sequence FROM conversation_counters WHERE conversation_id=$1`, convo.ID).Scan(&next); err != nil || next != 1 {
		t.Fatalf("counter: %d err=%v", next, err)
	}

	// Subscribe before the topic write.
	sub := r.Subscribe(ctx, "cgpool:convo.updated")
	defer sub.Close()

	// Set topic as member.
	req, _ = http.NewRequest("POST", ts.URL+"/conversations/"+convo.ID+"/topic",
		io.NopCloser(strings.NewReader(`{"topic":"  shipping plan  "}`)))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), "shipping plan") {
		t.Fatalf("topic: %d %s", resp.StatusCode, string(body))
	}
	msg, err := sub.ReceiveMessage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg.Payload, `"type":"conversation.updated"`) {
		t.Fatalf("broadcast: %s", msg.Payload)
	}
	var stored *string
	if err := pool.QueryRow(ctx,
		`SELECT topic FROM conversations WHERE id=$1`, convo.ID).Scan(&stored); err != nil || stored == nil || *stored != "shipping plan" {
		t.Fatalf("stored topic: %v", stored)
	}

	// Non-member cannot set topic (403).
	other := "user-" + shortHex()
	if _, err := pool.Exec(ctx, `
		INSERT INTO users (id, email, display_name) VALUES ($1,$2,'Other')`, other, other+"@poc.test"); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, other)
	if _, err := pool.Exec(ctx, `
		INSERT INTO company_members (company_id, user_id, role) VALUES ($1,$2,'member') ON CONFLICT DO NOTHING`,
		companyID, other); err != nil {
		t.Fatal(err)
	}
	tok2 := "tok6-" + shortHex()
	if _, err := pool.Exec(ctx, `
		INSERT INTO sessions (token_hash, user_id, expires_at, last_used_at)
		VALUES ($1,$2,NOW() + INTERVAL '7 days',NOW())`, HashToken(tok2), other); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, other)
	req, _ = http.NewRequest("POST", ts.URL+"/conversations/"+convo.ID+"/topic",
		io.NopCloser(strings.NewReader(`{"topic":"x"}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok2)
	req.Header.Set("x-company-id", companyID)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("non-member topic: %d", resp.StatusCode)
	}

	// Validation: empty title.
	req, _ = http.NewRequest("POST", ts.URL+"/conversations",
		io.NopCloser(strings.NewReader(`{"title":"  ","members":["`+peer+`"]}`)))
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

	// Validation: unknown member.
	req, _ = http.NewRequest("POST", ts.URL+"/conversations",
		io.NopCloser(strings.NewReader(`{"title":"X","members":["ghost-user"]}`)))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("unknown member: %d", resp.StatusCode)
	}

	// Validation: single member (no teammate).
	req, _ = http.NewRequest("POST", ts.URL+"/conversations",
		io.NopCloser(strings.NewReader(`{"title":"X"}`)))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("no teammate: %d", resp.StatusCode)
	}
}
