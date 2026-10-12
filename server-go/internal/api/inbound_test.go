package api

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

func signInbound(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestInboundEmailPersistsThreadAndPublishes(t *testing.T) {
	pool, r, ctx := testStack(t)
	userID, companyID, _, token := seedRestFixture(t, pool, ctx)
	agentID := "inbound-agent-" + companyID
	agentAddr := agentID + "@poc.test"
	if _, err := pool.Exec(ctx, `
		INSERT INTO participants (id, company_id, kind, name, role, initial, avatar_bg, status, email)
		VALUES ($1, $2, 'agent', 'Inbox Agent', 'helper', 'I', '#0af', 'resting', $3)`,
		agentID, companyID, agentAddr); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM messages WHERE conversation_id IN (SELECT id FROM conversations WHERE company_id=$1)`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM email_messages WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM conversations WHERE company_id=$1 AND kind='email'`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM participants WHERE id=$1`, agentID)
	})

	const secret = "poc-test-inbound-secret"
	t.Setenv("EMAIL_INBOUND_HMAC_SECRET", secret)
	srv := &Server{Auth: &Store{Pool: pool}, Agent: &agent.Store{Pool: pool}, Redis: r}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	payload := map[string]any{
		"messageId": "<orig-123@external.example>",
		"from":      "External Sender <sender@external.example>",
		"to":        []string{agentAddr},
		"subject":   "Hello from outside",
		"text":      "first inbound body",
	}
	raw, _ := json.Marshal(payload)

	// Missing signature → 401.
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/webhooks/email/inbound", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("unsigned: %d", resp.StatusCode)
	}

	// Valid signature → delivered.
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/webhooks/email/inbound", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Cgpool-Signature", signInbound(secret, raw))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		OK         bool `json:"ok"`
		Deliveries []struct {
			CompanyID      string `json:"companyId"`
			ConversationID string `json:"conversationId"`
			MessageID      string `json:"messageId"`
		} `json:"deliveries"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if resp.StatusCode != 200 || !out.OK || len(out.Deliveries) != 1 {
		t.Fatalf("deliver: %d ok=%v n=%d", resp.StatusCode, out.OK, len(out.Deliveries))
	}
	d := out.Deliveries[0]

	// email_messages row landed with direction='in', transport 'received'.
	var direction, transport, smtpID string
	if err := pool.QueryRow(ctx, `
		SELECT direction, transport_status, smtp_message_id FROM email_messages WHERE message_id=$1`, d.MessageID).
		Scan(&direction, &transport, &smtpID); err != nil {
		t.Fatalf("email_messages row: %v", err)
	}
	if direction != "in" || transport != "received" || smtpID != "orig-123@external.example" {
		t.Fatalf("email row: %s/%s/%s", direction, transport, smtpID)
	}

	// messages row exists in a kind='email' conversation. Only the RECOGNIZED
	// recipient is a member: an unrecognized sender is a synthetic
	// `external:<addr>` author marker, and conversations.members excludes those
	// (the members projection trigger skips the same prefix), so the sender
	// being absent here is correct rather than a missing member.
	var kind string
	var members []string
	if err := pool.QueryRow(ctx, `
		SELECT kind, members FROM conversations WHERE id=$1`, d.ConversationID).Scan(&kind, &members); err != nil {
		t.Fatal(err)
	}
	if kind != "email" || len(members) != 1 || members[0] != agentID {
		t.Fatalf("conversation: kind=%s members=%v, want [%s]", kind, members, agentID)
	}
	for _, m := range members {
		if strings.HasPrefix(m, "external:") {
			t.Fatalf("external author marker leaked into members: %v", members)
		}
	}

	// CH_MESSAGE_NEW was published with the recipient agent.
	sub := r.Subscribe(ctx, "cgpool:msg.new")
	payload2 := map[string]any{
		"messageId": "<reply-456@external.example>",
		"inReplyTo": "<orig-123@external.example>",
		"from":      "External Sender <sender@external.example>",
		"to":        []string{agentAddr},
		"subject":   "Re: Hello from outside",
		"text":      "threaded reply body",
	}
	raw2, _ := json.Marshal(payload2)
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/webhooks/email/inbound", bytes.NewReader(raw2))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Cgpool-Signature", signInbound(secret, raw2))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var out2 struct {
		OK         bool `json:"ok"`
		Deliveries []struct {
			ConversationID string `json:"conversationId"`
		} `json:"deliveries"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out2)
	resp.Body.Close()
	if resp.StatusCode != 200 || len(out2.Deliveries) != 1 {
		t.Fatalf("threaded deliver: %d n=%d", resp.StatusCode, len(out2.Deliveries))
	}
	// Threading: reply landed in the SAME conversation via In-Reply-To.
	if out2.Deliveries[0].ConversationID != d.ConversationID {
		t.Fatalf("threading broke: %s != %s", out2.Deliveries[0].ConversationID, d.ConversationID)
	}
	m2, err := sub.ReceiveMessage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ev map[string]any
	if err := json.Unmarshal([]byte(m2.Payload), &ev); err != nil {
		t.Fatal(err)
	}
	if ev["companyId"] != companyID {
		t.Fatalf("wake event company: %v", ev["companyId"])
	}

	// Message-ID dedup: redelivering the same messageId → deduplicated:true, no new row.
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/webhooks/email/inbound", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Cgpool-Signature", signInbound(secret, raw))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var dedup struct {
		OK           bool   `json:"ok"`
		Deduplicated bool   `json:"deduplicated"`
		MessageID    string `json:"messageId"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&dedup)
	resp.Body.Close()
	if resp.StatusCode != 200 || !dedup.Deduplicated || dedup.MessageID != d.MessageID {
		t.Fatalf("dedup: %d %+v", resp.StatusCode, dedup)
	}

	// Unknown recipient → 404.
	payload3 := map[string]any{
		"messageId": "<unknown-789@external.example>",
		"from":      "Who <who@external.example>",
		"to":        []string{"nobody@nowhere.example"},
		"subject":   "nope",
		"text":      "x",
	}
	raw3, _ := json.Marshal(payload3)
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/webhooks/email/inbound", bytes.NewReader(raw3))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Cgpool-Signature", signInbound(secret, raw3))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("unknown recipient: %d", resp.StatusCode)
	}

	// Secret unset → 503.
	t.Setenv("EMAIL_INBOUND_HMAC_SECRET", "")
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/webhooks/email/inbound", bytes.NewReader(raw))
	req.Header.Set("X-Cgpool-Signature", signInbound("poc-test-inbound-secret", raw))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 503 {
		t.Fatalf("disabled: %d", resp.StatusCode)
	}

	_ = fmt.Sprint(userID, token)
}
