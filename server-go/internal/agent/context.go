// Flat runtime context (agents/runtime/inproc-client.ts loadContext
// parity). This is separate from the legacy grouped ContextRow used by
// older internal callers. The HTTP runtime exposes one item per message,
// including conversation/author metadata, unread/self flags, quotes,
// reactions, and human-attention timestamps.
package agent

import (
	"context"
	"encoding/json"
	"time"
)

// ContextReaction is Node ReactionSummary's wire shape.
type ContextReaction struct {
	Emoji string   `json:"emoji"`
	Users []string `json:"users"`
}

// FlatContextItem mirrors Node ContextRow exactly at the JSON boundary.
type FlatContextItem struct {
	ID                string            `json:"id"`
	ConversationID    string            `json:"conversation_id"`
	CompanyID         *string           `json:"company_id"`
	ConversationTitle string            `json:"conversation_title"`
	ConversationKind  string            `json:"conversation_kind"`
	ConversationTopic *string           `json:"conversation_topic"`
	AuthorID          string            `json:"author_id"`
	AuthorKind        *string           `json:"author_kind"`
	AuthorName        string            `json:"author_name"`
	Body              string            `json:"body"`
	Kind              string            `json:"kind"`
	Sequence          int64             `json:"sequence"`
	CreatedAt         time.Time         `json:"created_at"`
	Attachment        json.RawMessage   `json:"attachment"`
	QuotedMessageID   *string           `json:"quoted_message_id"`
	Quoted            json.RawMessage   `json:"quoted"`
	ProjectName       *string           `json:"project_name"`
	IsUnread          bool              `json:"is_unread"`
	IsSelf            bool              `json:"is_self"`
	Reactions         []ContextReaction `json:"reactions"`
	HumanReactedAt    *time.Time        `json:"human_reacted_at"`
	HumanLastReadAt   *time.Time        `json:"human_last_read_at"`
}

// LoadAgentContextFlat implements the Node CTE in one query. The
// conversation IDs are caller-selected; agentID controls unread/self and
// human-attention semantics. Empty input returns an initialized empty
// array, not null.
func (s *Store) LoadAgentContextFlat(ctx context.Context, agentID string, convoIDs []string) ([]FlatContextItem, error) {
	if len(convoIDs) == 0 {
		return []FlatContextItem{}, nil
	}
	rows, err := s.Pool.Query(ctx, `
		WITH last_reads AS (
			SELECT conversation_id, last_read_at FROM conversation_reads WHERE user_id=$1
		), recent AS (
			SELECT m.id, m.conversation_id, m.author_id, m.kind, m.body, m.sequence,
			       m.created_at, m.attachment, m.quoted_message_id,
			       c.company_id, c.title AS conversation_title, c.kind AS conversation_kind,
			       c.topic AS conversation_topic, pr.name AS project_name,
			       p.kind AS author_kind, COALESCE(p.name,m.author_id) AS author_name,
			       COALESCE((SELECT last_read_at FROM last_reads lr WHERE lr.conversation_id=c.id), '1970-01-01'::timestamptz) AS last_read_at,
			       (SELECT MAX(cr.last_read_at) FROM conversation_reads cr
			          JOIN participants hp ON hp.id=cr.user_id AND hp.company_id=c.company_id
			         WHERE cr.conversation_id=c.id AND hp.kind='human') AS human_last_read_at
			  FROM conversations c
			  LEFT JOIN projects pr ON pr.id=c.project_id
			  JOIN LATERAL (SELECT * FROM messages mm WHERE mm.conversation_id=c.id ORDER BY mm.created_at DESC LIMIT 25) m ON true
			  LEFT JOIN participants p ON p.id=m.author_id AND p.company_id=c.company_id
			 WHERE c.id=ANY($2::text[])
		)
		SELECT id, conversation_id, company_id, conversation_title, conversation_kind, conversation_topic,
		       author_id, author_kind, author_name, body, kind, sequence, created_at, attachment,
		       quoted_message_id, human_last_read_at,
		       (SELECT jsonb_build_object('id',qm.id,'authorId',qm.author_id,'authorName',COALESCE(qp.name,qm.author_id),
		          'kind',qm.kind,'body',LEFT(qm.body,240),'sequence',qm.sequence)
		          FROM messages qm LEFT JOIN participants qp ON qp.id=qm.author_id AND qp.company_id=recent.company_id
		         WHERE qm.id=recent.quoted_message_id AND qm.conversation_id=recent.conversation_id) AS quoted,
		       (created_at > last_read_at AND author_id <> $1) AS is_unread,
		       (author_id = $1) AS is_self,
		       COALESCE((SELECT jsonb_agg(jsonb_build_object('emoji',x.emoji,'users',x.users) ORDER BY x.cnt DESC,x.emoji ASC)
		          FROM (SELECT emoji,COUNT(*)::int AS cnt,array_agg(user_id ORDER BY user_id) AS users
		                  FROM message_reactions WHERE message_id=recent.id GROUP BY emoji) x),'[]'::jsonb) AS reactions,
		       (SELECT MAX(mr.created_at) FROM message_reactions mr
		          JOIN participants pp ON pp.id=mr.user_id AND pp.company_id=recent.company_id
		         WHERE mr.message_id=recent.id AND pp.kind='human') AS human_reacted_at,
		       project_name
		  FROM recent ORDER BY conversation_id, created_at ASC`, agentID, convoIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]FlatContextItem, 0)
	for rows.Next() {
		var item FlatContextItem
		var companyID, authorKind, topic, quotedID, projectName *string
		var attachment, quoted, reactions json.RawMessage
		if err := rows.Scan(&item.ID, &item.ConversationID, &companyID, &item.ConversationTitle,
			&item.ConversationKind, &topic, &item.AuthorID, &authorKind, &item.AuthorName,
			&item.Body, &item.Kind, &item.Sequence, &item.CreatedAt, &attachment, &quotedID,
			&item.HumanLastReadAt, &quoted, &item.IsUnread, &item.IsSelf, &reactions,
			&item.HumanReactedAt, &projectName); err != nil {
			return nil, err
		}
		item.CompanyID, item.AuthorKind, item.ConversationTopic = companyID, authorKind, topic
		item.QuotedMessageID, item.ProjectName = quotedID, projectName
		item.Attachment, item.Quoted = attachment, quoted
		if len(reactions) > 0 && string(reactions) != "null" {
			_ = json.Unmarshal(reactions, &item.Reactions)
		}
		if item.Reactions == nil {
			item.Reactions = []ContextReaction{}
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
