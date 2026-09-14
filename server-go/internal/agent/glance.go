// cgpool glance — the agent's "what's happening" read (cli.ts
// cmdGlance parity): last 12 messages, seen-cursor advanced (shown ⇒
// seen), text or --json output. Deliberately exposes only the posted
// message stream + a private seen cursor — no composing/claim roster
// (positional-slot coordination is structurally unrepresentable).
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// GlanceRow is one message in the glance stream.
type GlanceRow struct {
	ID         string    `json:"id"`
	AuthorID   string    `json:"author_id"`
	AuthorName string    `json:"author_name"`
	Kind       string    `json:"kind"`
	Body       string    `json:"body"`
	CreatedAt  time.Time `json:"created_at"`
	Sequence   int64     `json:"sequence"`
}

// RecentMessages returns the last `limit` messages (newest-last) with
// display names resolved via participants (cli.ts cmdGlance query).
func (s *Store) RecentMessages(ctx context.Context, convoID string, limit int) ([]GlanceRow, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT m.id, m.author_id, COALESCE(p.name, m.author_id) AS author_name,
		       m.kind, m.body, m.created_at, m.sequence
		  FROM messages m
		  JOIN conversations c ON c.id = m.conversation_id
		  LEFT JOIN participants p ON p.id = m.author_id AND p.company_id = c.company_id
		 WHERE m.conversation_id = $1
		 ORDER BY m.created_at DESC
		 LIMIT $2`, convoID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]GlanceRow, 0, limit)
	for rows.Next() {
		var r GlanceRow
		if err := rows.Scan(&r.ID, &r.AuthorID, &r.AuthorName, &r.Kind, &r.Body, &r.CreatedAt, &r.Sequence); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Newest-last (the Node code reverses the DESC result).
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

// Glance renders the glance output for the agent and advances the seen
// cursor to the newest shown message. Renders text or JSON.
func Glance(ctx context.Context, s *Store, r RedisAccess, me, convoID string, asJSON bool) (string, error) {
	recent, err := s.RecentMessages(ctx, convoID, 12)
	if err != nil {
		return "", err
	}
	if len(recent) > 0 {
		r.RecordSeen(ctx, me, convoID, recent[len(recent)-1].Sequence)
	}
	if asJSON {
		out, err := json.MarshalIndent(map[string]any{
			"conversation_id": convoID,
			"recent":          recent,
		}, "", "  ")
		if err != nil {
			return "", err
		}
		return string(out), nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Glance into %s — last %d message(s):\n\n", convoID, len(recent))
	if len(recent) == 0 {
		b.WriteString("  (no messages yet)")
		return b.String(), nil
	}
	for _, m := range recent {
		t := m.CreatedAt.Format("15:04")
		tag := "   "
		if m.AuthorID == me {
			tag = "▸ME"
		}
		body := m.Body
		switch m.Kind {
		case "tool":
			body = "[tool call]"
		case "system":
			body = "[system]"
		default:
			body = truncate200(body)
		}
		fmt.Fprintf(&b, "  [%s] %s %s  %s: %s\n", m.ID, tag, t, m.AuthorName, body)
	}
	return b.String(), nil
}

// truncate200 mirrors cli.ts's body slice(0, 200) + newline flattening.
func truncate200(body string) string {
	body = strings.ReplaceAll(body, "\n", " \\n ")
	if len(body) > 200 {
		body = body[:200]
	}
	return body
}
