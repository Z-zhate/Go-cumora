package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
)

// inboundEmailPayload mirrors the Cloudflare Email Worker's parsed JSON
// (server/src/api/inbound-email.ts InboundPayload).
type inboundEmailPayload struct {
	MessageID     string   `json:"messageId"`
	InReplyTo     *string  `json:"inReplyTo"`
	References    []string `json:"references"`
	From          string   `json:"from"`
	To            []string `json:"to"`
	CC            []string `json:"cc"`
	Subject       string   `json:"subject"`
	Text          string   `json:"text"`
	HTML          *string  `json:"html"`
	RawSizeBytes  *int64   `json:"rawSizeBytes"`
	AutoSubmitted *string  `json:"autoSubmitted"`
}

var reAngle = regexp.MustCompile(`<([^<>]+)>`)

// parseInboundAddr splits "Name <addr@host>" into (addr, name).
func parseInboundAddr(s string) (string, string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", ""
	}
	if m := reAngle.FindStringSubmatch(s); m != nil {
		name := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(s, "<"+m[1]+">"), "<"+m[1]+">"))
		if name == "" {
			// "Name <addr>" form: everything before the angle block.
			idx := strings.Index(s, "<")
			if idx > 0 {
				name = strings.TrimSpace(s[:idx])
			}
		}
		return strings.ToLower(strings.TrimSpace(m[1])), name
	}
	return strings.ToLower(s), ""
}

// normalizeInboundMessageId strips angle brackets and lowercases (email.ts
// normalizeMessageId parity).
func normalizeInboundMessageID(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(strings.TrimSuffix(s, ">"), "<")
	return strings.ToLower(strings.TrimSpace(s))
}

// stripHTML is the coarse html→text fallback (inbound-email.ts stripHtml).
func stripHTML(html string) string {
	repl := []struct{ re, to string }{
		{`(?is)<script.*?</script>`, " "},
		{`(?is)<style.*?</style>`, " "},
		{`(?i)<br\s*/?>`, "\n"},
		{`(?i)</p>`, "\n\n"},
		{`(?s)<[^>]+>`, " "},
	}
	out := html
	for _, r := range repl {
		out = regexp.MustCompile(r.re).ReplaceAllString(out, r.to)
	}
	entities := map[string]string{"&nbsp;": " ", "&amp;": "&", "&lt;": "<", "&gt;": ">", "&quot;": `"`, "&#39;": "'"}
	for k, v := range entities {
		out = strings.ReplaceAll(out, k, v)
	}
	out = regexp.MustCompile(`[ \t]+\n`).ReplaceAllString(out, "\n")
	out = regexp.MustCompile(`\n{3,}`).ReplaceAllString(out, "\n\n")
	return strings.TrimSpace(out)
}

// resolveInboundRecipient maps an address to a participant in some tenant
// (agents carry participants.email; humans resolve via their auth email).
// Returns ("", false) when the address belongs to no tenant.
func (s *Server) resolveInboundRecipient(ctx context.Context, addr string) (participantID, companyID string, ok bool) {
	lc := strings.ToLower(strings.TrimSpace(addr))
	if lc == "" {
		return "", "", false
	}
	// Direct participants.email match (agents + already-minted humans).
	err := s.Auth.Pool.QueryRow(ctx, `
		SELECT id, company_id FROM participants
		 WHERE LOWER(email) = $1 AND departed_at IS NULL
		 LIMIT 1`, lc).Scan(&participantID, &companyID)
	if err == nil {
		return participantID, companyID, true
	}
	if err != pgx.ErrNoRows {
		return "", "", false
	}
	// Human fallback: users.auth email via company_members (the human's
	// cgpool address may not be minted on participants yet).
	err = s.Auth.Pool.QueryRow(ctx, `
		SELECT u.id, cm.company_id
		  FROM users u
		  JOIN company_members cm ON cm.user_id = u.id
		 WHERE LOWER(u.email) = $1
		 LIMIT 1`, lc).Scan(&participantID, &companyID)
	if err == nil {
		return participantID, companyID, true
	}
	return "", "", false
}

// resolveInboundSender maps the From: address within one tenant:
// known agent → known human → synthetic external:<addr> id.
func (s *Server) resolveInboundSender(ctx context.Context, fromAddr, companyID string) string {
	lc := strings.ToLower(strings.TrimSpace(fromAddr))
	var pid string
	err := s.Auth.Pool.QueryRow(ctx, `
		SELECT id FROM participants
		 WHERE LOWER(email) = $1 AND company_id = $2 AND departed_at IS NULL
		 LIMIT 1`, lc, companyID).Scan(&pid)
	if err == nil {
		return pid
	}
	err = s.Auth.Pool.QueryRow(ctx, `
		SELECT u.id FROM users u
		  JOIN company_members cm ON cm.user_id = u.id
		 WHERE LOWER(u.email) = $1 AND cm.company_id = $2
		 LIMIT 1`, lc, companyID).Scan(&pid)
	if err == nil {
		return pid
	}
	return "external:" + lc
}

// findOrCreateInboundEmailConversation threads by In-Reply-To / References
// onto an existing email_messages row, else creates a fresh kind='email'
// conversation (email.ts findOrCreateEmailConversation parity).
func (s *Server) findOrCreateInboundEmailConversation(ctx context.Context, companyID string, inReplyTo *string, references []string, subject string, memberIDs []string) (string, error) {
	candidates := []string{}
	if inReplyTo != nil && strings.TrimSpace(*inReplyTo) != "" {
		candidates = append(candidates, normalizeInboundMessageID(*inReplyTo))
	}
	for _, r := range references {
		if strings.TrimSpace(r) != "" {
			candidates = append(candidates, normalizeInboundMessageID(r))
		}
	}
	for _, c := range candidates {
		if c == "" {
			continue
		}
		var convoID string
		err := s.Auth.Pool.QueryRow(ctx, `
			SELECT conversation_id FROM email_messages
			 WHERE LOWER(smtp_message_id) = $1 AND company_id = $2
			 LIMIT 1`, c, companyID).Scan(&convoID)
		if err == nil {
			return convoID, nil
		}
	}
	membersJSON, _ := json.Marshal(memberIDs)
	convoID := "email-in-" + shortID() + shortID()[:6]
	if _, err := s.Auth.Pool.Exec(ctx, `
		INSERT INTO conversations (id, kind, title, members, company_id)
		VALUES ($1, 'email', $2, $3::jsonb, $4)`,
		convoID, subject, string(membersJSON), companyID); err != nil {
		return "", err
	}
	if _, err := s.Auth.Pool.Exec(ctx,
		`INSERT INTO conversation_counters (conversation_id, next_sequence) VALUES ($1, 1)`, convoID); err != nil {
		return "", err
	}
	return convoID, nil
}

// persistInboundEmail writes the messages + email_messages rows (direction
// 'in', transport_status 'received') in one transaction and returns the
// message id + sequence.
func (s *Server) persistInboundEmail(ctx context.Context, p inboundEmailPayload, messageIDNorm, convoID, companyID, authorID, body string) (messageID string, seq int64, err error) {
	tx, err := s.Auth.Pool.Begin(ctx)
	if err != nil {
		return "", 0, err
	}
	defer tx.Rollback(ctx)

	if err := tx.QueryRow(ctx, `
		INSERT INTO conversation_counters (conversation_id, next_sequence)
		VALUES ($1, 2)
		ON CONFLICT (conversation_id)
		DO UPDATE SET next_sequence = conversation_counters.next_sequence + 1
		RETURNING next_sequence - 1`, convoID).Scan(&seq); err != nil {
		return "", 0, err
	}

	messageID = "m-" + shortID() + shortID()[:6]
	if _, err := tx.Exec(ctx, `
		INSERT INTO messages (id, conversation_id, author_id, kind, body, sequence)
		VALUES ($1, $2, $3, 'text', $4, $5)`, messageID, convoID, authorID, body, seq); err != nil {
		return "", 0, err
	}

	toJSON, _ := json.Marshal(p.To)
	ccJSON, _ := json.Marshal(p.CC)
	refsJSON, _ := json.Marshal(p.References)
	var inReplyTo any
	if p.InReplyTo != nil && strings.TrimSpace(*p.InReplyTo) != "" {
		inReplyTo = normalizeInboundMessageID(*p.InReplyTo)
	}
	autoSubmitted := p.AutoSubmitted != nil && strings.TrimSpace(*p.AutoSubmitted) != "" &&
		strings.TrimSpace(strings.ToLower(*p.AutoSubmitted)) != "no"
	var rawSize any
	if p.RawSizeBytes != nil {
		rawSize = *p.RawSizeBytes
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO email_messages
		  (message_id, conversation_id, company_id, direction, transport_status,
		   smtp_message_id, in_reply_to, references_chain, subject, from_addr,
		   to_addrs, cc_addrs, html, raw_size_bytes, auto_submitted)
		VALUES ($1,$2,$3,'in','received',$4,$5,$6::jsonb,$7,$8,$9::jsonb,$10::jsonb,$11,$12,$13)
		ON CONFLICT DO NOTHING`,
		messageID, convoID, companyID, messageIDNorm, inReplyTo, string(refsJSON),
		p.Subject, p.From, string(toJSON), string(ccJSON), p.HTML, rawSize, autoSubmitted); err != nil {
		return "", 0, err
	}

	if _, err := tx.Exec(ctx,
		`UPDATE conversations SET updated_at = NOW() WHERE id = $1`, convoID); err != nil {
		return "", 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", 0, err
	}
	return messageID, seq, nil
}

// handleInboundEmail is the full webhook chain (router parity):
// HMAC gate → payload validation → Message-ID dedup → recipient/sender
// resolution → threading → persist → CH_MESSAGE_NEW wake.
func (s *Server) handleInboundEmail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 25<<20))
	if err != nil {
		writeErr(w, 400, "bad body")
		return
	}
	secret := strings.TrimSpace(os.Getenv("EMAIL_INBOUND_HMAC_SECRET"))
	if secret == "" {
		writeErr(w, 503, "inbound email disabled (EMAIL_INBOUND_HMAC_SECRET unset)")
		return
	}
	sig := r.Header.Get("X-Cgpool-Signature")
	if sig == "" {
		sig = r.Header.Get("X-Signature")
	}
	if !verifyInboundSignature(raw, sig, secret) {
		writeErr(w, 401, "bad signature")
		return
	}
	var p inboundEmailPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	if strings.TrimSpace(p.MessageID) == "" || strings.TrimSpace(p.From) == "" {
		writeErr(w, 400, "bad payload — need messageId + from")
		return
	}
	messageIDNorm := normalizeInboundMessageID(p.MessageID)
	if messageIDNorm == "" {
		writeErr(w, 400, "invalid messageId")
		return
	}

	// Message-ID dedup: the same delivery retried by the worker must not
	// create duplicate threads (unique index backstop + pre-check).
	var existingMsg string
	err = s.Auth.Pool.QueryRow(r.Context(),
		`SELECT message_id FROM email_messages WHERE LOWER(smtp_message_id) = $1 LIMIT 1`, messageIDNorm).Scan(&existingMsg)
	if err == nil {
		writeJSON(w, 200, map[string]any{"ok": true, "deduplicated": true, "messageId": existingMsg})
		return
	}

	subject := strings.TrimSpace(p.Subject)
	if subject == "" {
		subject = "(no subject)"
	}
	body := strings.TrimSpace(p.Text)
	if body == "" && p.HTML != nil {
		body = stripHTML(*p.HTML)
	}

	fromAddr, _ := parseInboundAddr(p.From)
	if fromAddr == "" {
		writeErr(w, 400, "unparseable from")
		return
	}

	// Collect all To/CC recipient addresses.
	rcpts := []string{}
	for _, list := range [][]string{p.To, p.CC} {
		for _, item := range list {
			if a, _ := parseInboundAddr(item); a != "" {
				rcpts = append(rcpts, a)
			}
		}
	}
	if len(rcpts) == 0 {
		writeErr(w, 400, "no recipients")
		return
	}

	type delivery struct {
		CompanyID      string `json:"companyId"`
		ConversationID string `json:"conversationId"`
		MessageID      string `json:"messageId"`
	}
	var deliveries []delivery
	for _, rcpt := range rcpts {
		rcptPID, rcptCompany, ok := s.resolveInboundRecipient(r.Context(), rcpt)
		if !ok {
			continue
		}
		senderID := s.resolveInboundSender(r.Context(), fromAddr, rcptCompany)

		// Every recognized recipient in THIS company joins the thread.
		memberSet := map[string]bool{senderID: true, rcptPID: true}
		for _, other := range rcpts {
			if pid, comp, ok2 := s.resolveInboundRecipient(r.Context(), other); ok2 && comp == rcptCompany {
				memberSet[pid] = true
			}
		}
		memberIDs := make([]string, 0, len(memberSet))
		for id := range memberSet {
			// Synthetic `external:<addr>` ids are inbound-author markers, not
			// workspace participants (they have no participants row). The
			// members projection already skips this prefix
			// (seed_conversation_members_from_projection filters
			// `member.id NOT LIKE 'external:%'`), so keeping them in
			// conversations.members would just make the two views disagree —
			// and any FK-checking reader treat the row as broken.
			if strings.HasPrefix(id, "external:") {
				continue
			}
			memberIDs = append(memberIDs, id)
		}

		convoID, err := s.findOrCreateInboundEmailConversation(r.Context(), rcptCompany, p.InReplyTo, p.References, subject, memberIDs)
		if err != nil {
			continue
		}
		msgID, _, err := s.persistInboundEmail(r.Context(), p, messageIDNorm, convoID, rcptCompany, senderID, body)
		if err != nil {
			// Unique-index race on smtp_message_id ⇒ dedup, not error.
			if strings.Contains(err.Error(), "uniq_email_messages_smtp_id") || strings.Contains(err.Error(), "duplicate key") {
				continue
			}
			continue
		}
		deliveries = append(deliveries, delivery{CompanyID: rcptCompany, ConversationID: convoID, MessageID: msgID})

		// Wake the recipient agents on CH_MESSAGE_NEW so their pods pick
		// the inbound mail up like any chat message.
		if s.Redis != nil {
			ev, _ := json.Marshal(map[string]any{
				"type":           "message.new",
				"messageId":      msgID,
				"conversationId": convoID,
				"companyId":      rcptCompany,
				"authorId":       senderID,
				"recipients":     []string{rcptPID},
			})
			_ = s.Redis.Publish(r.Context(), "cgpool:msg.new", string(ev))
		}
	}

	if len(deliveries) == 0 {
		writeErr(w, 404, "no recipient resolved to a known agent")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "deliveries": deliveries})
}

func verifyInboundSignature(raw []byte, got, secret string) bool {
	got = strings.TrimSpace(got)
	if strings.HasPrefix(strings.ToLower(got), "sha256=") {
		got = got[7:]
	}
	got = strings.ToLower(strings.TrimSpace(got))
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(raw)
	want := hex.EncodeToString(mac.Sum(nil))
	if len(got) != len(want) {
		return false
	}
	return hmac.Equal([]byte(want), []byte(got))
}

var _ = fmt.Sprintf
