// Boards REST surface (router.ts /boards parity): list + create.
// Create seeds the three default columns (Todo/Doing/Done at 1000/2000/
// 3000) in one transaction, then publishes CH_BOARDS board.changed so
// every connected client refetches the board list.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
	"github.com/jackc/pgx/v5/pgxpool"
)

// BoardRow is one board in the list shape.
type BoardRow struct {
	ID          string  `json:"id"`
	Title       string  `json:"title"`
	Description *string `json:"description"`
	CreatedBy   string  `json:"createdBy"`
	CreatedAt   string  `json:"createdAt"`
	UpdatedAt   string  `json:"updatedAt"`
}

// BoardStore is the DB surface.
type BoardStore struct {
	Pool  *pgxpool.Pool
	Redis agent.RedisAccess
}

// List returns the tenant's boards, newest-updated first.
func (s *BoardStore) List(ctx context.Context, companyID string) ([]BoardRow, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id, title, description, created_by, created_at, updated_at
		  FROM boards WHERE company_id = $1 ORDER BY updated_at DESC`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BoardRow, 0)
	for rows.Next() {
		var r BoardRow
		var createdAt, updatedAt time.Time
		if err := rows.Scan(&r.ID, &r.Title, &r.Description, &r.CreatedBy, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		r.CreatedAt = createdAt.Format(time.RFC3339)
		r.UpdatedAt = updatedAt.Format(time.RFC3339)
		out = append(out, r)
	}
	return out, rows.Err()
}

// Create makes a board with the default three columns and publishes
// board.created. Returns the new id.
func (s *BoardStore) Create(ctx context.Context, companyID, userID, title, description string) (string, error) {
	title = strings.TrimSpace(title)
	if len(title) > 200 {
		title = title[:200]
	}
	if title == "" {
		return "", fmt.Errorf("title required")
	}
	description = strings.TrimSpace(description)
	if len(description) > 4000 {
		description = description[:4000]
	}
	var desc *string
	if description != "" {
		desc = &description
	}
	id := fmt.Sprintf("board-%x", time.Now().UnixNano()%0xffffffffffff)
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `
		INSERT INTO boards (id, company_id, title, description, created_by)
		VALUES ($1, $2, $3, $4, $5)`, id, companyID, title, desc, userID); err != nil {
		return "", err
	}
	seeds := []string{"Todo", "Doing", "Done"}
	for i, seed := range seeds {
		colID := fmt.Sprintf("col-%x", time.Now().UnixNano()%0xffffffffffff+int64(i))
		if _, err := tx.Exec(ctx, `
			INSERT INTO board_columns (id, board_id, title, position)
			VALUES ($1, $2, $3, $4)`, colID, id, seed, (i+1)*1000); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	if s.Redis != nil {
		payload, _ := json.Marshal(map[string]any{
			"type":      "board.changed",
			"companyId": companyID,
			"kind":      "board.created",
			"boardId":   id,
			"actorId":   userID,
		})
		_ = s.Redis.Publish(ctx, "cumora:boards", string(payload))
	}
	return id, nil
}
