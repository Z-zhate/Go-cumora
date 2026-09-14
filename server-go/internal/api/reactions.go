// Reactions REST surface (router.ts POST /messages/:id/reactions parity):
// a membership-gated toggle — same endpoint adds and removes the caller's
// reaction. Non-removals toward an agent author bump that agent's climate
// (affinity/trust clamped to [-1,1]); un-reacting is never punitive.
// The aggregate (emoji/count/users-sorted) is broadcast on CH_REACTIONS
// with no per-recipient `mine` flag — clients derive mine locally.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

// ReactionAgg is one emoji's rollup.
type ReactionAgg struct {
	Emoji string   `json:"emoji"`
	Count int      `json:"count"`
	Users []string `json:"users"`
}

// ReactionStore is the DB surface.
type ReactionStore struct {
	Pool  *pgxpool.Pool
	Redis agent.RedisAccess
}

// Toggle flips the caller's reaction and returns the aggregate. The
// membership gate stays opaque (same 404 as a missing message).
func (s *ReactionStore) Toggle(ctx context.Context, companyID, userID, messageID, emoji string) ([]ReactionAgg, string, error) {
	emoji = strings.TrimSpace(emoji)
	if emoji == "" {
		return nil, "", fmt.Errorf("emoji required")
	}
	var conversationID, authorID string
	var members []string
	err := s.Pool.QueryRow(ctx, `
		SELECT m.conversation_id, m.author_id, c.members
		  FROM messages m
		  JOIN conversations c ON c.id = m.conversation_id
		 WHERE m.id = $1 AND c.company_id = $2 LIMIT 1`,
		messageID, companyID).Scan(&conversationID, &authorID, &members)
	if err != nil {
		return nil, "", fmt.Errorf("message not found")
	}
	inMembers := false
	for _, m := range members {
		if m == userID {
			inMembers = true
			break
		}
	}
	if !inMembers {
		// Opaque on permission denied (existence disclosure).
		return nil, "", fmt.Errorf("message not found")
	}

	// Toggle off if present, else insert.
	var existing int
	if err := s.Pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM message_reactions
		 WHERE message_id = $1 AND user_id = $2 AND emoji = $3`,
		messageID, userID, emoji).Scan(&existing); err != nil {
		return nil, "", err
	}
	wasRemoval := existing > 0
	if wasRemoval {
		if _, err := s.Pool.Exec(ctx, `
			DELETE FROM message_reactions WHERE message_id = $1 AND user_id = $2 AND emoji = $3`,
			messageID, userID, emoji); err != nil {
			return nil, "", err
		}
	} else {
		if _, err := s.Pool.Exec(ctx, `
			INSERT INTO message_reactions (message_id, user_id, emoji) VALUES ($1, $2, $3)
			ON CONFLICT DO NOTHING`, messageID, userID, emoji); err != nil {
			return nil, "", err
		}
		// Climate signal toward an AGENT author (guard inside).
		if err := BumpClimate(ctx, s.Pool, authorID, userID, 0.05, 0.02,
			fmt.Sprintf("received %s from %s", emoji, userID)); err != nil {
			// climate is advisory — a failure must not fail the toggle
			_ = err
		}
	}

	agg, err := s.aggregate(ctx, messageID)
	if err != nil {
		return nil, "", err
	}
	if s.Redis != nil {
		payload, _ := json.Marshal(map[string]any{
			"type": "message.reactions", "conversationId": conversationID,
			"companyId": companyID, "messageId": messageID, "reactions": agg,
		})
		_ = s.Redis.Publish(ctx, "cgpool:reactions", string(payload))
	}
	return agg, conversationID, nil
}

func (s *ReactionStore) aggregate(ctx context.Context, messageID string) ([]ReactionAgg, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT emoji, COUNT(*)::int AS count, array_agg(user_id ORDER BY user_id) AS users
		  FROM message_reactions WHERE message_id = $1
		 GROUP BY emoji ORDER BY count DESC, emoji ASC`, messageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReactionAgg{}
	for rows.Next() {
		var a ReactionAgg
		if err := rows.Scan(&a.Emoji, &a.Count, &a.Users); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// BumpClimate mirrors agents/climate.ts bumpClimate: no-op on
// self/no-delta/human authors; UPSERT clamps affinity+trust to [-1,1].
func BumpClimate(ctx context.Context, pool *pgxpool.Pool, agentID, aboutID string, affinity, trust float64, note string) error {
	if agentID == "" || aboutID == "" || agentID == aboutID {
		return nil
	}
	if affinity == 0 && trust == 0 {
		return nil
	}
	var kind string
	if err := pool.QueryRow(ctx, `SELECT kind FROM participants WHERE id = $1 LIMIT 1`, agentID).Scan(&kind); err != nil {
		return nil // missing participant → skip silently
	}
	if kind != "agent" {
		return nil
	}
	_, err := pool.Exec(ctx, `
		INSERT INTO agent_climate (agent_id, about_id, affinity, trust, last_note, updated_at)
		VALUES ($1, $2,
		        GREATEST(-1, LEAST(1, $3::real)),
		        GREATEST(-1, LEAST(1, $4::real)),
		        $5, NOW())
		ON CONFLICT (agent_id, about_id) DO UPDATE
		   SET affinity  = GREATEST(-1, LEAST(1, agent_climate.affinity + $3::real)),
		       trust     = GREATEST(-1, LEAST(1, agent_climate.trust    + $4::real)),
		       last_note = COALESCE($5, agent_climate.last_note),
		       updated_at = NOW()`,
		agentID, aboutID, affinity, trust, note)
	return err
}
