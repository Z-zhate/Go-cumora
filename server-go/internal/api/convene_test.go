package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

func TestConveneTranscriptMembershipGate(t *testing.T) {
	pool, _, ctx := testStack(t)
	userID, companyID, convoID, token := seedRestFixture(t, pool, ctx)
	sessionID := "sess-" + companyID
	outsiderID := "user-outsider-" + companyID
	outsiderToken := "tok-outsider-" + companyID
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, display_name) VALUES ($1, $2, 'Outsider')`, outsiderID, outsiderID+"@poc.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO company_members (company_id, user_id, role) VALUES ($1, $2, 'member')`, companyID, outsiderID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO sessions (token_hash, user_id, expires_at, last_used_at)
		VALUES ($1, $2, NOW() + INTERVAL '7 days', NOW())`, HashToken(outsiderToken), outsiderID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO convene_sessions (id, conversation_id, title, started_by, started_at, state)
		VALUES ($1, $2, 'live work session', $3, NOW(), 'live')`, sessionID, convoID, userID); err != nil {
		t.Fatal(err)
	}
	decision := `{"decision":"ship"}`
	if _, err := pool.Exec(ctx, `
		INSERT INTO convene_transcript (id, session_id, author_id, kind, body, sequence, decision, created_at)
		VALUES ($1, $2, $3, 'text', 'kickoff', 1, $4::jsonb, $5)`,
		"ct-"+companyID, sessionID, userID, decision, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM convene_transcript WHERE session_id = $1`, sessionID)
		_, _ = pool.Exec(ctx, `DELETE FROM convene_sessions WHERE id = $1`, sessionID)
		_, _ = pool.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, outsiderID)
		_, _ = pool.Exec(ctx, `DELETE FROM company_members WHERE company_id = $1 AND user_id = $2`, companyID, outsiderID)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, outsiderID)
	})

	srv := &Server{Auth: &Store{Pool: pool}, Agent: &agent.Store{Pool: pool}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	auth := func(req *http.Request, tok string) {
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("x-company-id", companyID)
	}

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/convene/"+sessionID+"/transcript", nil)
	auth(req, token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&rows)
	resp.Body.Close()
	if resp.StatusCode != 200 || len(rows) != 1 || rows[0]["sessionId"] != sessionID || rows[0]["authorId"] != userID {
		t.Fatalf("member transcript: %d %#v", resp.StatusCode, rows)
	}

	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/convene/"+sessionID+"/transcript", nil)
	auth(req, outsiderToken)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("outsider transcript must 404, got %d", resp.StatusCode)
	}
}
