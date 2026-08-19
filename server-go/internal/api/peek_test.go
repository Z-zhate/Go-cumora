package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

func TestPeekAgentChatsOwnerOnly(t *testing.T) {
	pool, _, ctx := testStack(t)
	_, companyID, _, ownerToken := seedRestFixture(t, pool, ctx)
	agentA := "peek-a-" + companyID
	agentB := "peek-b-" + companyID
	convoID := "peek-convo-" + companyID
	for _, id := range []string{agentA, agentB} {
		if _, err := pool.Exec(ctx, `INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status) VALUES ($1,$2,'agent',$3,'A','#0af','resting')`, id, companyID, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO conversations (id,kind,title,members,company_id) VALUES ($1,'direct','agent chat',$2::jsonb,$3)`, convoID, "[\""+agentA+"\",\""+agentB+"\"]", companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO messages (id,conversation_id,author_id,kind,body,sequence) VALUES ($1,$2,$3,'text','hello',1)`, "peek-msg-"+companyID, convoID, agentA); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM conversations WHERE id=$1`, convoID)
		_, _ = pool.Exec(ctx, `DELETE FROM participants WHERE company_id=$1 AND id = ANY($2::text[])`, companyID, []string{agentA, agentB})
	})

	srv := &Server{Auth: &Store{Pool: pool}, Agent: &agent.Store{Pool: pool}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	auth := func(req *http.Request, token string) {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("x-company-id", companyID)
	}
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/peek/agent-chats", nil)
	auth(req, ownerToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var list []map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&list)
	resp.Body.Close()
	if resp.StatusCode != 200 || len(list) != 1 || list[0]["id"] != convoID {
		t.Fatalf("peek list: %d %#v", resp.StatusCode, list)
	}

	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/peek/agent-chats/"+convoID+"/messages", nil)
	auth(req, ownerToken)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var messages []map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&messages)
	resp.Body.Close()
	if resp.StatusCode != 200 || len(messages) != 1 || messages[0]["authorId"] != agentA {
		t.Fatalf("peek messages: %d %#v", resp.StatusCode, messages)
	}
}
