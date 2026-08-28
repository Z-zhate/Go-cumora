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

func TestReactionToggle(t *testing.T) {
	pool, r, ctx := testStack(t)
	userID, companyID, convoID, token := seedRestFixture(t, pool, ctx)

	// A peer message authored by an AGENT participant so the climate
	// bump path fires on add.
	agentID := "agent-" + shortHex()
	if _, err := pool.Exec(ctx, `
		INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		VALUES ($1,$2,'agent','Ava','A','#123','avail') ON CONFLICT DO NOTHING`, agentID, companyID); err != nil {
		t.Fatal(err)
	}
	msgID := "m-" + shortHex()
	if _, err := pool.Exec(ctx, `
		INSERT INTO messages (id,conversation_id,author_id,kind,body,sequence,company_id)
		VALUES ($1,$2,$3,'text','react to me',1,$4)`, msgID, convoID, agentID, companyID); err != nil {
		t.Fatal(err)
	}

	srv := &Server{
		Auth:      &Store{Pool: pool},
		Agent:     &agent.Store{Pool: pool},
		Reactions: &ReactionStore{Pool: pool, Redis: r},
		Redis:     r,
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	auth := func(req *http.Request) {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("x-company-id", companyID)
	}
	toggle := func(tok string) (*http.Response, string) {
		req, _ := http.NewRequest("POST", ts.URL+"/messages/"+msgID+"/reactions",
			io.NopCloser(strings.NewReader(`{"emoji":"👍"}`)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("x-company-id", companyID)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(b)
	}

	// Subscribe before the first toggle.
	sub := r.Subscribe(ctx, "cumora:reactions")
	defer sub.Close()

	// Add.
	resp, body := toggle(token)
	if resp.StatusCode != 200 {
		t.Fatalf("add: %d %s", resp.StatusCode, body)
	}
	var out struct {
		Reactions []ReactionAgg `json:"reactions"`
	}
	_ = json.Unmarshal([]byte(body), &out)
	if len(out.Reactions) != 1 || out.Reactions[0].Emoji != "👍" || out.Reactions[0].Count != 1 {
		t.Fatalf("agg: %s", body)
	}
	if len(out.Reactions[0].Users) != 1 || out.Reactions[0].Users[0] != userID {
		t.Fatalf("users: %s", body)
	}

	// Broadcast on CH_REACTIONS.
	m, err := sub.ReceiveMessage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.Payload, `"type":"message.reactions"`) || !strings.Contains(m.Payload, msgID) {
		t.Fatalf("broadcast: %s", m.Payload)
	}

	// Climate bumped toward the agent author.
	var aff, trust float64
	if err := pool.QueryRow(ctx,
		`SELECT affinity, trust FROM agent_climate WHERE agent_id=$1 AND about_id=$2`,
		agentID, userID).Scan(&aff, &trust); err != nil {
		t.Fatalf("climate row missing: %v", err)
	}
	if aff < 0.04 || trust < 0.01 {
		t.Fatalf("climate: aff=%f trust=%f", aff, trust)
	}

	// Toggle again → removed, climate unchanged (not punitive).
	resp, body = toggle(token)
	if resp.StatusCode != 200 {
		t.Fatalf("remove: %d %s", resp.StatusCode, body)
	}
	_ = json.Unmarshal([]byte(body), &out)
	if len(out.Reactions) != 0 {
		t.Fatalf("after remove: %s", body)
	}
	var aff2 float64
	if err := pool.QueryRow(ctx,
		`SELECT affinity FROM agent_climate WHERE agent_id=$1 AND about_id=$2`,
		agentID, userID).Scan(&aff2); err != nil || aff2 < 0.04 {
		t.Fatalf("climate docked on remove: %f err=%v", aff2, err)
	}

	// Non-member cannot toggle (opaque 404).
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
	tok2 := "tok4-" + shortHex()
	if _, err := pool.Exec(ctx, `
		INSERT INTO sessions (token_hash, user_id, expires_at, last_used_at)
		VALUES ($1,$2,NOW() + INTERVAL '7 days',NOW())`, HashToken(tok2), outsider); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, outsider)
	resp, _ = toggle(tok2)
	if resp.StatusCode != 404 {
		t.Fatalf("non-member: %d", resp.StatusCode)
	}

	// Missing message → 404.
	req, _ := http.NewRequest("POST", ts.URL+"/messages/nope/reactions",
		io.NopCloser(strings.NewReader(`{"emoji":"x"}`)))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp2, _ := http.DefaultClient.Do(req)
	resp2.Body.Close()
	if resp2.StatusCode != 404 {
		t.Fatalf("missing msg: %d", resp2.StatusCode)
	}

	// Empty emoji → 400.
	req, _ = http.NewRequest("POST", ts.URL+"/messages/"+msgID+"/reactions",
		io.NopCloser(strings.NewReader(`{"emoji":"  "}`)))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp2, _ = http.DefaultClient.Do(req)
	resp2.Body.Close()
	if resp2.StatusCode != 400 {
		t.Fatalf("empty emoji: %d", resp2.StatusCode)
	}

}
