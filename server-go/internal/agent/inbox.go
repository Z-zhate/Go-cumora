// cumora inbox — the agent's unread mailbox (cli.ts cmdInbox +
// inproc-client.ts loadInbox parity): unread peer messages grouped by
// conversation, rendered text or JSON, with quoted-original inlining.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// InboxAttachment mirrors the StoredAttachment shape used in rendering.
type InboxAttachment struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	URL  string `json:"url"`
	Size int64  `json:"size,omitempty"`
}

// QuotedMessageSummary is the inlined quoted-original.
type QuotedMessageSummary struct {
	ID         string `json:"id"`
	AuthorID   string `json:"authorId"`
	AuthorName string `json:"authorName"`
	Kind       string `json:"kind"`
	Body       string `json:"body"`
	Sequence   int64  `json:"sequence"`
}

// InboxRow is one unread message (wire shape parity with InboxRow).
type InboxRow struct {
	ID                string                 `json:"id"`
	ConversationID    string                 `json:"conversation_id"`
	CompanyID         *string                `json:"company_id"`
	ConversationTitle string                 `json:"conversation_title"`
	ConversationKind  string                 `json:"conversation_kind"`
	ConversationTopic *string                `json:"conversation_topic"`
	AuthorID          string                 `json:"author_id"`
	AuthorKind        *string                `json:"author_kind"`
	AuthorName        string                 `json:"author_name"`
	Body              string                 `json:"body"`
	Kind              string                 `json:"kind"`
	Sequence          int64                  `json:"sequence"`
	CreatedAt         time.Time              `json:"created_at"`
	Attachment        json.RawMessage        `json:"attachment"`
	QuotedMessageID   *string                `json:"quoted_message_id"`
	Quoted            *QuotedMessageSummary  `json:"quoted"`
	Poll              json.RawMessage        `json:"poll,omitempty"`
}

// LoadAgentInbox returns the agent's unread messages (the loadInbox
// query, including the members-GIN forced plan via enable_seqscan=off
// on a dedicated connection).
func (s *Store) LoadAgentInbox(ctx context.Context, agentID string) ([]InboxRow, error) {
	conn, err := s.Pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SET enable_seqscan = off"); err != nil {
		return nil, err
	}
	defer conn.Exec(ctx, "RESET enable_seqscan")

	rows, err := conn.Query(ctx, `
		WITH convos AS (
		   SELECT c.id, c.company_id,
		          c.title AS conversation_title, c.kind AS conversation_kind, c.topic AS conversation_topic,
		          COALESCE(cr.last_read_at, '1970-01-01T00:00:00Z'::timestamptz) AS lr_at,
		          COALESCE(cr.last_read_message_id, '') AS lr_id,
		          EXISTS (
		            SELECT 1 FROM conversation_mutes mu
		             WHERE mu.user_id = $1 AND mu.conversation_id = c.id
		               AND (mu.muted_until IS NULL OR mu.muted_until > NOW())
		          ) AS muted
		     FROM conversations c
		     LEFT JOIN conversation_reads cr ON cr.user_id = $1 AND cr.conversation_id = c.id
		    WHERE c.members @> to_jsonb(ARRAY[$1::text])
		)
		SELECT
		   m.id, m.conversation_id, co.company_id,
		   co.conversation_title, co.conversation_kind, co.conversation_topic,
		   m.author_id, p.kind AS author_kind, COALESCE(p.name, m.author_id) AS author_name,
		   m.body, m.kind, m.sequence, m.created_at, m.attachment, m.quoted_message_id,
		   (
		     SELECT jsonb_build_object(
		       'id', qm.id, 'authorId', qm.author_id,
		       'authorName', COALESCE(qp.name, qm.author_id),
		       'kind', qm.kind, 'body', LEFT(qm.body, 240), 'sequence', qm.sequence
		     )
		       FROM messages qm
		       LEFT JOIN participants qp ON qp.id = qm.author_id AND qp.company_id = co.company_id
		      WHERE qm.id = m.quoted_message_id AND qm.conversation_id = m.conversation_id
		   ) AS quoted
		  FROM convos co
		  JOIN LATERAL (
		    SELECT * FROM messages mm
		     WHERE mm.conversation_id = co.id
		       AND mm.author_id <> $1
		       AND ROW(mm.created_at, mm.id) > ROW(co.lr_at, co.lr_id)
		       AND (
		         NOT co.muted
		         OR co.conversation_kind = 'direct'
		         OR EXISTS (
		           SELECT 1 FROM regexp_matches(mm.body, '@([[:alnum:]_-]+)', 'g') mention
		            WHERE LOWER(mention[1]) = LOWER($1)
		         )
		         OR EXISTS (
		           SELECT 1 FROM messages quoted
		            WHERE quoted.id = mm.quoted_message_id
		              AND quoted.conversation_id = mm.conversation_id
		              AND quoted.author_id = $1
		         )
		       )
		     ORDER BY mm.created_at ASC, mm.id ASC
		     LIMIT 200
		  ) m ON true
		  LEFT JOIN participants p ON p.id = m.author_id AND p.company_id = co.company_id
		 ORDER BY m.created_at ASC, m.id ASC
		 LIMIT 200`, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []InboxRow{}
	for rows.Next() {
		var r InboxRow
		var quoted json.RawMessage
		if err := rows.Scan(&r.ID, &r.ConversationID, &r.CompanyID,
			&r.ConversationTitle, &r.ConversationKind, &r.ConversationTopic,
			&r.AuthorID, &r.AuthorKind, &r.AuthorName,
			&r.Body, &r.Kind, &r.Sequence, &r.CreatedAt, &r.Attachment, &r.QuotedMessageID,
			&quoted); err != nil {
			return nil, err
		}
		if len(quoted) > 0 && string(quoted) != "null" {
			var q QuotedMessageSummary
			if json.Unmarshal(quoted, &q) == nil {
				r.Quoted = &q
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Inbox renders the mailbox for the agent (filtered by convo when
// given), text or JSON.
func Inbox(ctx context.Context, s *Store, me, filterConvo string, asJSON bool) (string, error) {
	items, err := s.LoadAgentInbox(ctx, me)
	if err != nil {
		return "", err
	}
	filtered := items
	if filterConvo != "" {
		filtered = nil
		for _, it := range items {
			if it.ConversationID == filterConvo {
				filtered = append(filtered, it)
			}
		}
	}
	if asJSON {
		out, err := json.MarshalIndent(filtered, "", "  ")
		if err != nil {
			return "", err
		}
		return string(out), nil
	}
	if len(filtered) == 0 {
		return fmt.Sprintf("(inbox empty for %s)", me), nil
	}

	byConvo := map[string][]InboxRow{}
	for _, it := range filtered {
		byConvo[it.ConversationID] = append(byConvo[it.ConversationID], it)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d unread message(s) for %s, across %d conversation(s):\n\n",
		len(filtered), me, len(byConvo))
	for convoID, msgs := range byConvo {
		head := msgs[0]
		fmt.Fprintf(&b, "# %s  [%s]  %q\n", convoID, head.ConversationKind, head.ConversationTitle)
		if head.ConversationTopic != nil && *head.ConversationTopic != "" {
			fmt.Fprintf(&b, "  Topic: %s\n", *head.ConversationTopic)
		}
		for _, m := range msgs {
			t := m.CreatedAt.Format("15:04")
			body := m.Body
			if m.Kind == "tool" {
				body = "[tool call]"
			} else {
				body = strings.ReplaceAll(body, "\n", " \\n ")
				if len(body) > 240 {
					body = body[:240]
				}
			}
			fmt.Fprintf(&b, "  [%s]  %s  %s: %s\n", m.ID, t, m.AuthorName, body)
			if m.QuotedMessageID != nil && *m.QuotedMessageID != "" {
				if m.Quoted != nil {
					qBody := strings.ReplaceAll(m.Quoted.Body, "\n", " \\n ")
					if len(qBody) > 180 {
						qBody = qBody[:180]
					}
					fmt.Fprintf(&b, "    ↩ quoting [%s] %s: %s\n", m.Quoted.ID, m.Quoted.AuthorName, qBody)
				} else {
					fmt.Fprintf(&b, "    ↩ quoting [%s] (original deleted)\n", *m.QuotedMessageID)
				}
			}
			if att := renderAttachment(m.Attachment); att != "" {
				b.WriteString(att)
			}
		}
		b.WriteString("\n")
	}
	b.WriteString("when you're done deciding what to do (reply / react / dm / nothing), run `cumora ack <convo_id>` to clear that conversation from your inbox so the next wake-up doesn't see it again. `cumora ack --all` clears everything in your inbox.")
	return b.String(), nil
}

// renderAttachment mirrors cli.ts renderAttachment.
func renderAttachment(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var att InboxAttachment
	if json.Unmarshal(raw, &att) != nil || att.URL == "" {
		return ""
	}
	size := ""
	if att.Size > 0 {
		size = fmt.Sprintf(" %dB", att.Size)
	}
	return fmt.Sprintf("    ↳ [%s] %s%s → %s\n", att.Kind, att.Name, size, att.URL)
}
