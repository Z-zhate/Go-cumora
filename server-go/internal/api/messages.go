// Message history REST surface (router.ts GET /conversations/:id/messages
// parity): membership-gated, cursor-paginated (before=<sequence>,
// limit clamp 1-500, default 80), ascending — the historical contract.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// MessageRow is one transcript message (API shape).
type MessageRow struct {
	ID              string          `json:"id"`
	ConversationID  string          `json:"conversationId"`
	AuthorID        string          `json:"authorId"`
	Kind            string          `json:"kind"`
	Body            string          `json:"body"`
	Sequence        int64           `json:"sequence"`
	Tool            json.RawMessage `json:"tool"`
	Attachment      json.RawMessage `json:"attachment"`
	Poll            json.RawMessage `json:"poll"`
	PollTallies     []PollTallyRow  `json:"pollTallies"`
	QuotedMessageID *string         `json:"quotedMessageId"`
	Quoted          json.RawMessage `json:"quoted"`
	Reactions       []ReactionAgg   `json:"reactions"`
	ReplyCount      int             `json:"replyCount"`
	CreatedAt       time.Time       `json:"createdAt"`
	Email           *EmailMsgRow    `json:"email"`
}

// PollTallyRow is one option's rollup in a message.
type PollTallyRow struct {
	OptionID string   `json:"optionId"`
	Count    int      `json:"count"`
	VoterIDs []string `json:"voterIds"`
}

// EmailMsgRow is the typed email payload for kind='email' rows.
type EmailMsgRow struct {
	Subject         string   `json:"subject"`
	From            string   `json:"from"`
	To              []string `json:"to"`
	CC              []string `json:"cc"`
	Direction       string   `json:"direction"`
	TransportStatus string   `json:"transportStatus"`
	TransportError  *string  `json:"transportError"`
	SMTPMessageID   *string  `json:"smtpMessageId"`
	InReplyTo       *string  `json:"inReplyTo"`
	HasHTML         bool     `json:"hasHtml"`
	AutoSubmitted   bool     `json:"autoSubmitted"`
}

// MessageStore is the DB surface.
type MessageStore struct {
	Pool *pgxpool.Pool
}

// List returns a page of messages, ascending (membership is enforced
// by the caller via ResolveConversationMember).
func (s *MessageStore) List(ctx context.Context, convoID, companyID string, before *int64, limit int) ([]MessageRow, error) {
	if limit < 1 {
		limit = 80
	}
	if limit > 500 {
		limit = 500
	}
	query := `
		SELECT
			m.id, m.conversation_id, m.author_id, m.kind, m.body, m.sequence,
			m.tool, m.attachment, m.poll,
			COALESCE((
			  SELECT jsonb_agg(jsonb_build_object(
			    'optionId', pv.option_id,
			    'count', pv.cnt,
			    'voterIds', pv.voter_ids
			  ) ORDER BY pv.cnt DESC, pv.option_id ASC)
			    FROM (
			      SELECT option_id,
			             COUNT(*)::int AS cnt,
			             array_agg(voter_participant_id ORDER BY voter_participant_id) AS voter_ids
			        FROM poll_votes
			       WHERE message_id = m.id
			       GROUP BY option_id
			    ) pv
			), '[]'::jsonb) AS poll_tallies,
			m.quoted_message_id, m.created_at,
			(SELECT jsonb_build_object('id', qm.id, 'authorId', qm.author_id, 'kind', qm.kind, 'body', LEFT(qm.body,240), 'sequence', qm.sequence)
			   FROM messages qm WHERE qm.id=m.quoted_message_id AND qm.conversation_id=m.conversation_id) AS quoted,
			COALESCE((SELECT jsonb_agg(jsonb_build_object('emoji', x.emoji, 'count', x.cnt, 'users', x.users))
			   FROM (SELECT emoji, COUNT(*)::int AS cnt, array_agg(user_id ORDER BY user_id) AS users
			           FROM message_reactions WHERE message_id=m.id GROUP BY emoji ORDER BY cnt DESC, emoji ASC) x), '[]'::jsonb) AS reactions,
			(SELECT COUNT(*)::int FROM messages rm WHERE rm.quoted_message_id=m.id) AS reply_count,
			(
			  SELECT jsonb_build_object(
			    'subject', em.subject, 'from', em.from_addr, 'to', em.to_addrs,
			    'cc', em.cc_addrs, 'direction', em.direction,
			    'transportStatus', em.transport_status, 'transportError', em.transport_error,
			    'smtpMessageId', em.smtp_message_id, 'inReplyTo', em.in_reply_to,
			    'hasHtml', em.html IS NOT NULL, 'autoSubmitted', em.auto_submitted
			  ) FROM email_messages em WHERE em.message_id = m.id
			) AS email
		  FROM messages m
		 WHERE m.conversation_id = $1 AND m.company_id = $2`
	args := []any{convoID, companyID}
	if before != nil {
		args = append(args, *before)
		query += fmt.Sprintf(` AND m.sequence < $%d`, len(args))
	}
	args = append(args, limit)
	query += fmt.Sprintf(` ORDER BY m.sequence DESC LIMIT $%d`, len(args))

	rows, err := s.Pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	// The query fetches newest-first; flip to the ascending contract.
	out := []MessageRow{}
	for rows.Next() {
		var r MessageRow
		var tallies, quoted, reactions, email json.RawMessage
		if err := rows.Scan(&r.ID, &r.ConversationID, &r.AuthorID, &r.Kind, &r.Body, &r.Sequence,
			&r.Tool, &r.Attachment, &r.Poll, &tallies, &r.QuotedMessageID, &r.CreatedAt,
			&r.Quoted, &r.Reactions, &r.ReplyCount, &email); err != nil {
			return nil, err
		}
		if len(tallies) > 0 && string(tallies) != "null" {
			_ = json.Unmarshal(tallies, &r.PollTallies)
		}
		if len(quoted) > 0 && string(quoted) != "null" {
			r.Quoted = append(json.RawMessage(nil), quoted...)
		}
		if len(reactions) > 0 && string(reactions) != "null" {
			_ = json.Unmarshal(reactions, &r.Reactions)
		}
		if len(email) > 0 && string(email) != "null" {
			_ = json.Unmarshal(email, &r.Email)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

// ListReplies returns the direct replies to one root message, ascending
// (GET /conversations/:id/messages/:rootId/replies parity).
func (s *MessageStore) ListReplies(ctx context.Context, convoID, companyID, rootID string, limit int) ([]MessageRow, error) {
	if limit < 1 {
		limit = 80
	}
	if limit > 500 {
		limit = 500
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT
			m.id, m.conversation_id, m.author_id, m.kind, m.body, m.sequence,
			m.tool, m.attachment, m.poll,
			'[]'::jsonb AS poll_tallies,
			m.quoted_message_id, m.created_at,
			NULL::jsonb AS email
		  FROM messages m
		 WHERE m.conversation_id = $1 AND m.company_id = $2 AND m.quoted_message_id = $3
		 ORDER BY m.sequence ASC LIMIT $4`, convoID, companyID, rootID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MessageRow{}
	for rows.Next() {
		var r MessageRow
		if err := rows.Scan(&r.ID, &r.ConversationID, &r.AuthorID, &r.Kind, &r.Body,
			&r.Sequence, &r.Tool, &r.Attachment, &r.Poll, &r.PollTallies,
			&r.QuotedMessageID, &r.CreatedAt, &r.Email); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
