// Card creation REST surface (router.ts POST /boards/:id/cards parity):
// position defaults to end of the destination column (+1000), the column
// must live in the board (opaque 404 otherwise), title/description are
// parsed for @-mentions at write time, and the assignment itself counts
// as a mention for the assignee.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// ErrColumnNotFound maps to the 404 on a foreign column.
var ErrColumnNotFound = fmt.Errorf("column not found")

// CreatedCard echoes id/position/mentions back to the client.
type CreatedCard struct {
	ID       string   `json:"id"`
	Position int      `json:"position"`
	Mentions []string `json:"mentions"`
}

// CreateCard inserts a card into a board column, bumps the board's
// updated_at, and publishes card.changed(card.created).
func (s *BoardStore) CreateCard(ctx context.Context, companyID, userID, boardID, title, description, columnID string, assigneeID *string) (*CreatedCard, error) {
	title = strings.TrimSpace(title)
	if len(title) > 200 {
		title = title[:200]
	}
	description = strings.TrimSpace(description)
	if len(description) > 8000 {
		description = description[:8000]
	}
	var desc *string
	if description != "" {
		desc = &description
	}
	columnID = strings.TrimSpace(columnID)
	if title == "" {
		return nil, fmt.Errorf("title required")
	}
	if columnID == "" {
		return nil, fmt.Errorf("columnId required")
	}
	// Column must belong to the board we're touching.
	var one int
	if err := s.Pool.QueryRow(ctx,
		`SELECT 1 FROM board_columns WHERE id = $1 AND board_id = $2 LIMIT 1`,
		columnID, boardID).Scan(&one); err != nil {
		return nil, ErrColumnNotFound
	}
	var maxPos *int
	if err := s.Pool.QueryRow(ctx,
		`SELECT MAX(position) FROM board_cards WHERE column_id = $1`, columnID).Scan(&maxPos); err != nil {
		return nil, err
	}
	position := 1000
	if maxPos != nil {
		position = *maxPos + 1000
	}
	// Mentions parsed off title + description combined.
	combined := title
	if description != "" {
		combined += "\n" + description
	}
	mentions, err := ParseMentions(ctx, s.Pool, companyID, combined)
	if err != nil {
		return nil, err
	}
	if mentions == nil {
		mentions = []string{}
	}
	mentionsJSON, _ := json.Marshal(mentions)
	id := fmt.Sprintf("card-%x", time.Now().UnixNano()%0xffffffffffff)
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO board_cards
		  (id, board_id, column_id, title, description, position, assignee_id, mentions, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9)`,
		id, boardID, columnID, title, desc, position, assigneeID, string(mentionsJSON), userID); err != nil {
		return nil, err
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE boards SET updated_at = NOW() WHERE id = $1`, boardID); err != nil {
		return nil, err
	}
	if s.Redis != nil {
		payload, _ := json.Marshal(map[string]any{
			"type":      "board.changed",
			"companyId": companyID,
			"kind":      "card.created",
			"boardId":   boardID,
			"cardId":    id,
			"columnId":  columnID,
			"mentions":  mentions,
			"actorId":   userID,
		})
		_ = s.Redis.Publish(ctx, "cumora:boards", string(payload))
	}
	return &CreatedCard{ID: id, Position: position, Mentions: mentions}, nil
}
