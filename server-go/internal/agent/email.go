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

	// The cgpool address: <id>.<slug>@<domain> (GO_MIGRATION §6.3).
	slug, err := s.companySlug(ctx, companyID)
	if err != nil {
		return "", 0, "", false, err
	}
	fromAddr := fmt.Sprintf("%s.%s@%s", authorID, slug, "cgpool.app")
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

// EmailWhoami returns the agent's synthesized email address (cli.ts
// emailWhoami parity: "<agent>@<company-slug>.cgpool.invalid").
func (s *Store) EmailWhoami(ctx context.Context, companyID, agentID string) (string, error) {
	slug, err := s.companySlug(ctx, companyID)
	if err != nil {
		return "", err
	}
	return agentID + "@" + slug + ".cgpool.invalid", nil
}

// EmailInboxRow is one email conversation in the inbox list.
type EmailInboxRow struct {
	ConversationID string    `json:"conversationId"`
	Subject        string    `json:"subject"`
	LastAt         time.Time `json:"lastAt"`
	Unread         bool      `json:"unread"`
}

// EmailInbox lists email conversations the agent is on, latest first.
func (s *Store) EmailInbox(ctx context.Context, companyID, agentID string, unreadOnly bool, limit int) ([]EmailInboxRow, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}

	rows, err := s.Pool.Query(ctx, `
		SELECT c.id, COALESCE(c.title, '') AS subject, COALESCE(MAX(m.created_at), c.created_at) AS last_at,
			NOT EXISTS (SELECT 1 FROM conversation_reads cr WHERE cr.conversation_id = c.id AND cr.user_id = $2) AS unread
		FROM conversations c
		LEFT JOIN messages m ON m.conversation_id = c.id
		WHERE c.kind = 'email' AND c.company_id = $1 AND c.members @> to_jsonb(ARRAY[$2::text])
		GROUP BY c.id, c.title, c.created_at
		ORDER BY last_at DESC
		LIMIT $3`,
		companyID, agentID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EmailInboxRow
	for rows.Next() {
		var r EmailInboxRow
		if err := rows.Scan(&r.ConversationID, &r.Subject, &r.LastAt, &r.Unread); err != nil {
			return nil, err
		}
		if unreadOnly && !r.Unread {
			continue
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// EmailMessage is one message inside an email thread.
type EmailMessage struct {
	ID        string    `json:"id"`
	AuthorID  string    `json:"authorId"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"createdAt"`
	Kind      string    `json:"kind"`
}

// EmailThread returns the conversation's messages oldest-first (capped).
func (s *Store) EmailThread(ctx context.Context, companyID, convoID string, tail int) ([]EmailMessage, error) {
	if tail <= 0 || tail > 500 {
		tail = 100
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT m.id, m.author_id, COALESCE(m.body, ''), m.created_at, m.kind
		FROM messages m
		JOIN conversations c ON c.id = m.conversation_id
		WHERE c.id = $1 AND c.company_id = $2 AND c.kind = 'email'
		ORDER BY m.sequence ASC
		LIMIT $3`, convoID, companyID, tail)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EmailMessage
	for rows.Next() {
		var m EmailMessage
		if err := rows.Scan(&m.ID, &m.AuthorID, &m.Body, &m.CreatedAt, &m.Kind); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ContactRow is one contact row (agents + humans + external mail).
type ContactRow struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

// Contacts lists the workspace's users (substring filter against id / display_name / email).
func (s *Store) Contacts(ctx context.Context, companyID, query string) ([]ContactRow, error) {
	like := "%" + query + "%"
	rows, err := s.Pool.Query(ctx, `
		SELECT u.id, COALESCE(u.display_name, u.id), COALESCE(u.email, '')
		FROM users u
		JOIN company_members cm ON cm.user_id = u.id AND cm.company_id = $1
		WHERE ($2 = '' OR u.id ILIKE $3 OR u.display_name ILIKE $3 OR u.email ILIKE $3)
		ORDER BY u.display_name ASC LIMIT 50`,
		companyID, query, like)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ContactRow
	for rows.Next() {
		var c ContactRow
		if err := rows.Scan(&c.ID, &c.Name, &c.Email); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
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

// ensureEmailParticipants gives every email-thread member a participants row.
//
// External correspondents are not cgpool users — they arrive as raw addresses
// (`partner@x.test`) or as opaque caller-supplied ids. The members projection
// trigger FKs participants(id, company_id), so without this the conversation
// insert fails and no email can be sent to anyone outside the workspace.
// Ids that already exist are left untouched (ON CONFLICT DO NOTHING); anything
// else is registered as kind='external' so it renders as a correspondent
// rather than a person in the roster UIs.
func (s *Store) ensureEmailParticipants(ctx context.Context, companyID string, ids []string) error {
	seen := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		addr := extractAddr(id)
		initial := "?"
		if r := []rune(addr); len(r) > 0 {
			initial = strings.ToUpper(string(r[0]))
		}
		if _, err := s.Pool.Exec(ctx, `
			INSERT INTO participants (id, company_id, kind, name, initial, avatar_bg, status)
			VALUES ($1,$2,'external',$3,$4,'#8899AA','avail')
			ON CONFLICT (id, company_id) DO NOTHING`,
			id, companyID, addr, initial); err != nil {
			return err
		}
	}
	return nil
}

// emailMemberIDs resolves recipients to conversation members the way the Node
// implementation does (cli.ts send/resolveEmailRecipient): a recipient becomes
// a member only when it maps to an in-house participant — by id, or by an
// address that matches a participant's email. Bare external addresses are
// merely correspondents; they still receive the mail through the provider, but
// they are NOT conversation members. That keeps conversation_members (and the
// roster the UI renders) to real workspace people, and matches the "external:<addr>" 
// inbound convention where non-users have no participants row.
func (s *Store) emailMemberIDs(ctx context.Context, companyID string, recipients []string) ([]string, error) {
	out := []string{}
	for _, raw := range recipients {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if strings.HasPrefix(raw, "external:") {
			continue // inbound-only marker: never a routable member
		}
		var id string
		// By participant id.
		err := s.Pool.QueryRow(ctx, `
			SELECT id FROM participants
			 WHERE id = $1 AND company_id = $2 AND departed_at IS NULL LIMIT 1`,
			raw, companyID).Scan(&id)
		if err != nil {
			// By email address ("Name <addr>" tolerated).
			err = s.Pool.QueryRow(ctx, `
				SELECT id FROM participants
				 WHERE LOWER(email) = LOWER($1) AND company_id = $2 AND departed_at IS NULL LIMIT 1`,
				extractAddr(raw), companyID).Scan(&id)
		}
		if err == nil {
			out = append(out, id)
		}
	}
	return out, nil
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

// EmailSendNew composes a fresh outbound email (cli.ts cmdEmailSend
// parity): creates (or reuses) a kind='email' conversation with the
// sender + recipients as members, claims a sequence, inserts the
// message + email_messages row, and finalizes through the provider
// (RESEND_API_KEY unset → mock 'sent'). Returns the conversation so
// callers can show the thread.
func (s *Store) EmailSendNew(ctx context.Context, r RedisAccess, sender EmailSender, companyID, authorID string, toAddrs []string, subject, body string) (messageID, convoID string, sequence int64, transportStatus string, err error) {
	if len(toAddrs) == 0 {
		return "", "", 0, "", fmt.Errorf("no recipients")
	}
	slug, err := s.companySlug(ctx, companyID)
	if err != nil {
		return "", "", 0, "", err
	}
	fromAddr := fmt.Sprintf("%s.%s@%s", authorID, slug, "cgpool.app")
	subject = strings.TrimSpace(subject)
	if subject == "" {
		subject = "(no subject)"
	}

	// Reuse the most recent thread containing exactly sender + first recipient.
	convoID = ""
	var id string
	err = s.Pool.QueryRow(ctx, `
		SELECT c.id FROM conversations c
		 WHERE c.kind='email' AND c.company_id=$1
		   AND c.members @> to_jsonb(ARRAY[$2::text]) AND c.members @> to_jsonb(ARRAY[$3::text])
		 ORDER BY c.updated_at DESC LIMIT 1`, companyID, authorID, toAddrs[0]).Scan(&id)
	if err == nil {
		convoID = id
	} else {
		convoID = "conv-email-" + shortID()
		// Only IN-HOUSE recipients become members (Node cli.ts parity): a bare
		// external address is a correspondent reached through the provider, not
		// a workspace participant. Listing it as a member would fail the
		// conversation_members FK (no participants row) — and minting one would
		// wrongly put an outsider on the roster.
		inHouse, err := s.emailMemberIDs(ctx, companyID, toAddrs)
		if err != nil {
			return "", "", 0, "", err
		}
		members := append([]string{authorID}, inHouse...)
		// The author is a caller-supplied id and may itself lack a row.
		if err := s.ensureEmailParticipants(ctx, companyID, members); err != nil {
			return "", "", 0, "", err
		}
		if _, err := s.Pool.Exec(ctx, `
			INSERT INTO conversations (id, company_id, kind, title, members)
			VALUES ($1,$2,'email',$3,$4::jsonb)`, convoID, companyID, subject, members); err != nil {
			return "", "", 0, "", err
		}
		if _, err := s.Pool.Exec(ctx, `
			INSERT INTO conversation_counters (conversation_id, next_sequence) VALUES ($1, 1)
			 ON CONFLICT (conversation_id) DO NOTHING`, convoID); err != nil {
			return "", "", 0, "", err
		}
	}

	seq, err := s.ClaimSequence(ctx, convoID)
	if err != nil {
		return "", convoID, 0, "", err
	}
	messageID = "msg-" + shortID()
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return "", convoID, 0, "", err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `
		INSERT INTO messages (id, conversation_id, author_id, kind, body, sequence, company_id)
		VALUES ($1,$2,$3,'text',$4,$5,$6)`,
		messageID, convoID, authorID, body, seq, companyID); err != nil {
		return "", convoID, 0, "", err
	}
	toJSON, _ := json.Marshal(toAddrs)
	if _, err := tx.Exec(ctx, `
		INSERT INTO email_messages
		  (message_id, conversation_id, company_id, direction, transport_status,
		   smtp_message_id, in_reply_to, references_chain, subject, from_addr, to_addrs, cc_addrs)
		VALUES ($1,$2,$3,'out','sending',$4,NULL,'[]'::jsonb,$5,$6,$7::jsonb,'[]'::jsonb)`,
		messageID, convoID, companyID, messageID, subject, fromAddr, string(toJSON)); err != nil {
		return "", convoID, 0, "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", convoID, 0, "", err
	}

	smtpID := messageID
	transportStatus = "sent"
	if sender == nil {
		sender = MockEmailSender{}
	}
	if smtpID2, serr := sender.Send(ctx, fromAddr, subject, body, toAddrs, nil, "", "", messageID); serr != nil {
		transportStatus = "failed"
		_, _ = s.Pool.Exec(ctx,
			`UPDATE email_messages SET transport_status='failed', transport_error=$2 WHERE message_id=$1`,
			messageID, serr.Error())
		return messageID, convoID, seq, transportStatus, nil
	} else if smtpID2 != "" {
		smtpID = smtpID2
	}
	_, _ = s.Pool.Exec(ctx,
		`UPDATE email_messages SET transport_status='sent', smtp_message_id=$2 WHERE message_id=$1`,
		messageID, smtpID)

	payload, _ := json.Marshal(map[string]any{
		"type": "message.new", "companyId": companyID, "conversationId": convoID,
	})
	_ = r.Publish(ctx, "cgpool:msg.new", string(payload))
	return messageID, convoID, seq, transportStatus, nil
}
