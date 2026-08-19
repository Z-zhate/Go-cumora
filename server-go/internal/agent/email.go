// Email reply (email.ts replyInEmailConversation parity, core path):
// when a reply lands in a kind='email' conversation it is promoted to a
// real outbound email — write-first (persist 'sending' before the
// network hop, so a send failure leaves a retryable row), then send via
// an injectable provider (the default is the Resend mock: RESEND_API_KEY
// unset → status 'sent' with the local Message-ID, matching the Node
// mock mode). Message-ID is committed first so provider-side dedup
// prevents duplicate delivery.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// EmailParent is the anchoring outbound email row.
type EmailParent struct {
	SMTPMessageID   *string
	ReferencesChain []string
	Subject         string
	FromAddr        string
	ToAddrs         []string
	CCAddrs         []string
}

// EmailSender is the injectable provider (Resend or mock).
type EmailSender interface {
	// Send returns the provider message id when accepted.
	Send(ctx context.Context, from, subject, text string, to, cc []string, inReplyTo, references, messageID string) (smtpID string, err error)
}

// MockEmailSender is the default: RESEND_API_KEY unset → accepted with
// the local Message-ID (Node mock-mode parity).
type MockEmailSender struct{}

// Send implements EmailSender (always accepted, dedup by Message-ID).
func (MockEmailSender) Send(_ context.Context, _, subject, _ string, _ []string, _ []string, _, _, messageID string) (string, error) {
	return messageID, nil
}

var reSubjectPrefix = regexp.MustCompile(`^(re|fwd|fw)\s*:`)

// EmailReply promotes a chat reply into an outbound email.
func (s *Store) EmailReply(ctx context.Context, r RedisAccess, sender EmailSender, convoID, companyID, authorID, body string, autoSubmitted bool) (messageID string, sequence int64, transportStatus string, mock bool, err error) {
	var p EmailParent
	var refsRaw json.RawMessage
	var toRaw, ccRaw json.RawMessage
	err = s.Pool.QueryRow(ctx, `
		SELECT em.smtp_message_id, em.references_chain, em.subject,
		       em.from_addr, em.to_addrs, em.cc_addrs
		  FROM email_messages em
		 WHERE em.conversation_id = $1
		 ORDER BY em.created_at DESC
		 LIMIT 1`, convoID).Scan(&p.SMTPMessageID, &refsRaw, &p.Subject, &p.FromAddr, &toRaw, &ccRaw)
	if err != nil {
		return "", 0, "", false, fmt.Errorf("conversation %s has no email_messages parent", convoID)
	}
	_ = json.Unmarshal(refsRaw, &p.ReferencesChain)
	_ = json.Unmarshal(toRaw, &p.ToAddrs)
	_ = json.Unmarshal(ccRaw, &p.CCAddrs)

	// The cumora address: <id>.<slug>@<domain> (GO_MIGRATION §6.3).
	slug, err := s.companySlug(ctx, companyID)
	if err != nil {
		return "", 0, "", false, err
	}
	fromAddr := fmt.Sprintf("%s.%s@%s", authorID, slug, "cumora.app")
	selfAddrs := map[string]bool{strings.ToLower(fromAddr): true}

	// Reply-all semantics vs continue-thread (parent from self).
	parentFromIsSelf := selfAddrs[strings.ToLower(extractAddr(p.FromAddr))]
	var replyTo, replyCc []string
	if parentFromIsSelf {
		replyTo = filterSelf(p.ToAddrs, selfAddrs)
		replyCc = filterSelf(p.CCAddrs, selfAddrs)
	} else {
		replyTo = filterSelf(append([]string{p.FromAddr}, p.ToAddrs...), selfAddrs)
		replyCc = filterSelf(p.CCAddrs, selfAddrs)
	}
	if len(replyTo) == 0 {
		return "", 0, "", false, fmt.Errorf("no remaining recipients after self-removal for %s", convoID)
	}

	subject := p.Subject
	if !reSubjectPrefix.MatchString(strings.ToLower(subject)) {
		subject = "Re: " + subject
	}
	references := append([]string{}, p.ReferencesChain...)
	if p.SMTPMessageID != nil && *p.SMTPMessageID != "" {
		references = append(references, *p.SMTPMessageID)
	}
	inReplyTo := ""
	if p.SMTPMessageID != nil {
		inReplyTo = *p.SMTPMessageID
	}
	messageID = "msg-" + shortID()

	// Sequence claim (kind='email' skips the verbatim gate).
	seq, err := s.ClaimSequence(ctx, convoID)
	if err != nil {
		return "", 0, "", false, err
	}
	// Write-first: persist the row + the chat message BEFORE the send.
	refsJSON, _ := json.Marshal(references)
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return "", 0, "", false, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `
		INSERT INTO messages (id, conversation_id, author_id, kind, body, sequence, company_id)
		VALUES ($1,$2,$3,'text',$4,$5,$6)`,
		messageID, convoID, authorID, body, seq, companyID); err != nil {
		return "", 0, "", false, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO email_messages
		  (message_id, conversation_id, company_id, direction, transport_status,
		   smtp_message_id, in_reply_to, references_chain, subject, from_addr, to_addrs, cc_addrs)
		VALUES ($1,$2,$3,'out','sending',$4,$5,$6::jsonb,$7,$8,$9::jsonb,$10::jsonb)`,
		messageID, convoID, companyID, messageID, inReplyTo, refsJSON, subject,
		fromAddr, jsonArrayMany(replyTo), jsonArrayMany(replyCc)); err != nil {
		return "", 0, "", false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", 0, "", false, err
	}

	// Send (mock by default), then finalize the row.
	smtpID := messageID
	transportStatus = "sent"
	if sender == nil {
		sender = MockEmailSender{}
	}
	if smtpID2, serr := sender.Send(ctx, fromAddr, subject, body, replyTo, replyCc, inReplyTo, strings.Join(references, ","), messageID); serr != nil {
		transportStatus = "failed"
		_, _ = s.Pool.Exec(ctx, `
			UPDATE email_messages SET transport_status='failed', transport_error=$2, smtp_message_id=$3
			WHERE message_id=$1`, messageID, serr.Error(), smtpID)
	} else {
		smtpID = smtpID2
		_, _ = s.Pool.Exec(ctx, `
			UPDATE email_messages SET transport_status='sent', smtp_message_id=$2 WHERE message_id=$1`,
			messageID, smtpID)
	}

	// CH_MESSAGE_NEW so the thread fans out to other members.
	ev, _ := json.Marshal(map[string]any{
		"type": "message.new", "conversationId": convoID, "companyId": companyID,
		"message": map[string]any{
			"id": messageID, "conversationId": convoID, "authorId": authorID,
			"kind": "text", "body": body, "sequence": seq,
			"at": time.Now().UTC().Format(time.RFC3339),
		},
	})
	_ = r.Publish(ctx, chMessageNew, string(ev))
	return messageID, seq, transportStatus, true, nil
}

func (s *Store) companySlug(ctx context.Context, companyID string) (string, error) {
	var slug string
	err := s.Pool.QueryRow(ctx, `SELECT slug FROM companies WHERE id = $1`, companyID).Scan(&slug)
	return slug, err
}

func extractAddr(line string) string {
	if i := strings.LastIndexByte(line, '<'); i >= 0 && strings.HasSuffix(line, ">") {
		return strings.TrimSuffix(line[i+1:], ">")
	}
	return line
}

func filterSelf(addrs []string, self map[string]bool) []string {
	var out []string
	for _, a := range addrs {
		if !self[strings.ToLower(extractAddr(a))] {
			out = append(out, a)
		}
	}
	return out
}
