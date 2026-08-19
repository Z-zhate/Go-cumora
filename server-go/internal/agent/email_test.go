package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func seedEmailFixture(t *testing.T, s *Store, ctx context.Context) (agentID, companyID, convoID string) {
	t.Helper()
	agentID, companyID = seedMemoryFixture(t, s, ctx)
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	convoID = "convo-email-" + ns
	// Email conversation with one inbound parent row.
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO conversations (id,kind,title,members,company_id) VALUES ($1,'email','thread',$2::jsonb,$3)`,
		convoID, fmt.Sprintf(`["%s","external@example.com"]`, agentID), companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO conversation_counters (conversation_id,next_sequence) VALUES ($1,2)`, convoID); err != nil {
		t.Fatal(err)
	}
	parent := "m-parent-" + ns
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO messages (id,conversation_id,author_id,kind,body,sequence,company_id)
		VALUES ($1,$2,'external@example.com','text','any updates?',1,$3)`,
		parent, convoID, companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO email_messages
		  (message_id, conversation_id, company_id, direction, transport_status,
		   smtp_message_id, subject, from_addr, to_addrs, cc_addrs)
		VALUES ($1,$2,$3,'in','received','<ext123@example.com>','status check',
		        'External <external@example.com>', $4::jsonb, '[]'::jsonb)`,
		parent, convoID, companyID, jsonArray(agentID+".poc-test@cumora.app")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.Pool.Exec(ctx, `DELETE FROM email_messages WHERE conversation_id=$1`, convoID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM messages WHERE conversation_id=$1`, convoID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM conversations WHERE company_id=$1`, companyID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM participants WHERE company_id=$1`, companyID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
	})
	return agentID, companyID, convoID
}

func TestEmailReplyPromotion(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, companyID, convoID := seedEmailFixture(t, s, ctx)

	// Reply in the email conversation → promoted to an outbound email.
	res, err := Reply(ctx, s, r, agentID, convoID, "all good, shipping now", ReplyFlags{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Seq != 2 || res.HeldReason != "" {
		t.Fatalf("reply: %+v", res)
	}
	// Outbound row: sent, threading anchored, subject Re: prefixed.
	var direction, status, subject, inReplyTo string
	var refsRaw []byte
	var toRaw []byte
	err = s.Pool.QueryRow(ctx, `
		SELECT direction, transport_status, subject, in_reply_to, references_chain, to_addrs
		  FROM email_messages WHERE conversation_id=$1 AND direction='out'`,
		convoID).Scan(&direction, &status, &subject, &inReplyTo, &refsRaw, &toRaw)
	if err != nil {
		t.Fatal(err)
	}
	if direction != "out" || status != "sent" {
		t.Fatalf("outbound: %s/%s", direction, status)
	}
	if !strings.HasPrefix(subject, "Re: ") {
		t.Fatalf("subject prefix: %q", subject)
	}
	if !strings.Contains(string(refsRaw), "ext123@example.com") {
		t.Fatalf("references: %s", refsRaw)
	}
	if !strings.Contains(string(toRaw), "external@example.com") {
		t.Fatalf("to: %s", toRaw)
	}

	// Failing provider → row stays failed (retryable).
	bad := &failingSender{}
	_, _, status2, _, err := s.EmailReply(ctx, r, bad, convoID, companyID, agentID, "retry me", true)
	if err != nil {
		t.Fatal(err)
	}
	if status2 != "failed" {
		t.Fatalf("failed provider status: %s", status2)
	}
	var failedStatus string
	_ = s.Pool.QueryRow(ctx, `
		SELECT transport_status FROM email_messages
		 WHERE conversation_id=$1 AND direction='out'
		 ORDER BY created_at DESC LIMIT 1`, convoID).Scan(&failedStatus)
	if failedStatus != "failed" {
		t.Fatalf("persisted status: %s", failedStatus)
	}
}

type failingSender struct{}

func (failingSender) Send(_ context.Context, _, _, _ string, _ []string, _ []string, _, _, _ string) (string, error) {
	return "", fmt.Errorf("provider rejected")
}

