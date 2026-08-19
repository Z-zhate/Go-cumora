package api

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
	"github.com/cuczhangyi/go-cumora/server-go/internal/document"
	"github.com/gorilla/websocket"
)

func TestMainWSDocumentSubscribeUsesTenantGate(t *testing.T) {
	pool, _, ctx := testStack(t)
	userID, companyID, _, _ := seedRestFixture(t, pool, ctx)
	docID := "doc-ws-" + companyID
	if _, err := pool.Exec(ctx, `INSERT INTO documents (id, company_id, title, created_by) VALUES ($1,$2,'WS doc',$3)`, docID, companyID, userID); err != nil {
		t.Fatal(err)
	}
	ticket := "ws-ticket-" + companyID
	if _, err := pool.Exec(ctx, `INSERT INTO ws_tickets (token_hash,user_id,expires_at) VALUES ($1,$2,NOW()+INTERVAL '60 seconds')`, HashToken(ticket), userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM ws_tickets WHERE token_hash=$1`, HashToken(ticket))
		_, _ = pool.Exec(ctx, `DELETE FROM documents WHERE id=$1`, docID)
	})

	srv := &Server{Auth: &Store{Pool: pool}, Agent: &agent.Store{Pool: pool}, DocRooms: document.NewManager(pool)}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws?t=" + ticket
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var hello map[string]any
	if err := conn.ReadJSON(&hello); err != nil {
		t.Fatal(err)
	}
	if hello["type"] != "hello" {
		t.Fatalf("hello frame: %#v", hello)
	}
	if err := conn.WriteJSON(map[string]any{"type": "doc.subscribe", "documentId": docID}); err != nil {
		t.Fatal(err)
	}
	var syncFrame map[string]any
	if err := conn.ReadJSON(&syncFrame); err != nil {
		t.Fatal(err)
	}
	if syncFrame["type"] != "doc.sync" || syncFrame["documentId"] != docID || syncFrame["stateB64"] == "" {
		t.Fatalf("sync frame: %#v", syncFrame)
	}

}
