// Conversations REST surface (router.ts GET /conversations parity):
// the sidebar list — direct-chat titles resolved from the partner,
// last-message preview (email subject/direction surfaced), per-user
// unread counts + mute state, caller-membership scoping.
package api

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// LastMessagePreview is the nested sidebar preview.
type LastMessagePreview struct {
	ID         string          `json:"id"`
	AuthorID   string          `json:"authorId"`
	Kind       string          `json:"kind"`
	Body       string          `json:"body"`
	Tool       json.RawMessage `json:"tool"`
	Attachment json.RawMessage `json:"attachment"`
	CreatedAt  time.Time       `json:"createdAt"`
	Email      *EmailPreview   `json:"email"`
}

// EmailPreview surfaces subject/direction for email conversations.
type EmailPreview struct {
	Subject   string `json:"subject"`
	Direction string `json:"direction"`
	From      string `json:"from"`
}

// ConversationRow is one sidebar row.
type ConversationRow struct {
	ID           string              `json:"id"`
	Kind         string              `json:"kind"`
	Title        string              `json:"title"`
	Subtitle     *string             `json:"subtitle"`
	Topic        *string             `json:"topic"`
	Members      []string            `json:"members"`
	Pinned       bool                `json:"pinned"`
	Tag          *string             `json:"tag"`
	PulledBy     json.RawMessage     `json:"pulledBy"`
	ProjectID    *string             `json:"projectId"`
	ProjectName  *string             `json:"projectName"`
	ProjectColor *string             `json:"projectColor"`
	CreatedAt    time.Time           `json:"createdAt"`
	UpdatedAt    time.Time           `json:"updatedAt"`
	Muted        bool                `json:"muted"`
	MutedUntil   *time.Time          `json:"mutedUntil"`
	LastMessage  *LastMessagePreview `json:"lastMessage"`
	UnreadCount  int                 `json:"unreadCount"`
}

// ConversationStore is the DB surface.
type ConversationStore struct {
	Pool *pgxpool.Pool
}

// MarkRead upserts the caller's read receipt (membership-gated by the
// caller via ResolveConversationMember; router.ts POST /:id/read parity).
func (s *ConversationStore) MarkRead(ctx context.Context, userID, convoID string) error {
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO conversation_reads (user_id, conversation_id, last_read_at)
		VALUES ($1, $2, NOW())
		ON CONFLICT (user_id, conversation_id) DO UPDATE SET last_read_at = NOW()`,
		userID, convoID)
	return err
}

// List returns the caller's conversations in the tenant (sidebar
// shape, members-scoped).
func (s *ConversationStore) List(ctx context.Context, userID, companyID string) ([]ConversationRow, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT
			c.id, c.kind,
			CASE
			  WHEN c.kind = 'direct' THEN COALESCE(other_participant.name, c.title)
			  ELSE c.title
			END AS title,
			c.subtitle, c.topic, c.members, c.pinned, c.tag, c.pulled_by,
			c.project_id, p.name, p.color,
			c.created_at, c.updated_at,
			(mu.user_id IS NOT NULL AND (mu.muted_until IS NULL OR mu.muted_until > NOW())) AS muted,
			mu.muted_until,
			(
			  SELECT json_build_object(
			    'id', m.id,
			    'authorId', m.author_id,
			    'kind', m.kind,
			    'body', m.body,
			    'tool', m.tool,
			    'attachment', m.attachment,
			    'createdAt', m.created_at,
			    'email', (
			      SELECT jsonb_build_object('subject', em.subject, 'direction', em.direction, 'from', em.from_addr)
			        FROM email_messages em
			       WHERE em.message_id = m.id
			    )
			  )
			  FROM messages m
			  WHERE m.conversation_id = c.id
			  ORDER BY m.sequence DESC
			  LIMIT 1
			) AS last_message,
			COALESCE((
			  SELECT COUNT(*)::int
			    FROM messages m
			   WHERE m.conversation_id = c.id
			     AND m.author_id <> $1
			     AND m.created_at > COALESCE(
			       (SELECT last_read_at FROM conversation_reads WHERE user_id = $1 AND conversation_id = c.id),
			       '1970-01-01T00:00:00Z'::timestamptz
			     )
			), 0) AS unread_count
		  FROM conversations c
		  LEFT JOIN projects p ON p.id = c.project_id
		  LEFT JOIN conversation_mutes mu ON mu.conversation_id = c.id AND mu.user_id = $1
		  LEFT JOIN LATERAL (
		    SELECT p_other.name
		      FROM jsonb_array_elements_text(c.members) WITH ORDINALITY AS member(id, ord)
		      JOIN participants p_other
		        ON p_other.id = member.id AND p_other.company_id = c.company_id
		     WHERE member.id <> $1
		     ORDER BY member.ord
		     LIMIT 1
		  ) other_participant ON c.kind = 'direct'
		 WHERE c.company_id = $2
		   AND c.members @> to_jsonb(ARRAY[$1::text])
		 ORDER BY c.pinned DESC, c.updated_at DESC`,
		userID, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ConversationRow, 0)
	for rows.Next() {
		var r ConversationRow
		var members []string
		var pulledBy, projectID, projectName, projectColor *string
		var lastRaw json.RawMessage
		var tag *string
		if err := rows.Scan(&r.ID, &r.Kind, &r.Title, &r.Subtitle, &r.Topic, &members, &r.Pinned,
			&tag, &pulledBy, &projectID, &projectName, &projectColor,
			&r.CreatedAt, &r.UpdatedAt, &r.Muted, &r.MutedUntil, &lastRaw, &r.UnreadCount); err != nil {
			return nil, err
		}
		r.Members = members
		r.Tag = tag
		r.PulledBy = json.RawMessage(emptyToNull(pulledBy))
		r.ProjectID = projectID
		r.ProjectName = projectName
		r.ProjectColor = projectColor
		if len(lastRaw) > 0 && string(lastRaw) != "null" {
			var lm LastMessagePreview
			if json.Unmarshal(lastRaw, &lm) == nil {
				r.LastMessage = &lm
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func emptyToNull(s *string) []byte {
	if s == nil {
		return nil
	}
	b, _ := json.Marshal(s)
	return b
}
