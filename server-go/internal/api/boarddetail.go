// Board detail REST surface (router.ts GET /boards/:id parity): the
// full snapshot the Boards view hydrates off — board + ordered columns
// + cards ordered within each column + per-card comment counts.
// Board access is requireBoardAccess parity: tenant-gated, and the
// board must belong to the caller's company (opaque 404 otherwise).
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// BoardColumn is one column in the detail snapshot.
type BoardColumn struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Position  int    `json:"position"`
	CreatedAt string `json:"createdAt"`
}

// BoardCard is one card in the detail snapshot.
type BoardCard struct {
	ID           string   `json:"id"`
	BoardID      string   `json:"boardId"`
	ColumnID     string   `json:"columnId"`
	Title        string   `json:"title"`
	Description  *string  `json:"description"`
	Position     int      `json:"position"`
	AssigneeID   *string  `json:"assigneeId"`
	Mentions     []string `json:"mentions"`
	CommentCount int      `json:"commentCount"`
	CreatedBy    string   `json:"createdBy"`
	CreatedAt    string   `json:"createdAt"`
	UpdatedAt    string   `json:"updatedAt"`
}

// BoardDetail is the hydrated board snapshot.
type BoardDetail struct {
	ID          string        `json:"id"`
	Title       string        `json:"title"`
	Description *string       `json:"description"`
	CreatedBy   string        `json:"createdBy"`
	CreatedAt   string        `json:"createdAt"`
	UpdatedAt   string        `json:"updatedAt"`
	Columns     []BoardColumn `json:"columns"`
	Cards       []BoardCard   `json:"cards"`
}

// ErrBoardNotFound maps to the opaque 404 (missing OR cross-tenant).
var ErrBoardNotFound = fmt.Errorf("not found")

// Get returns the full board snapshot. companyID is the caller's
// tenant; a board in another company is indistinguishable from a
// missing one.
func (s *BoardStore) Get(ctx context.Context, companyID, boardID string) (*BoardDetail, error) {
	var d BoardDetail
	var createdAt, updatedAt time.Time
	err := s.Pool.QueryRow(ctx, `
		SELECT id, title, description, created_by, created_at, updated_at
		  FROM boards WHERE id = $1 LIMIT 1`, boardID).
		Scan(&d.ID, &d.Title, &d.Description, &d.CreatedBy, &createdAt, &updatedAt)
	if err == pgx.ErrNoRows {
		return nil, ErrBoardNotFound
	}
	if err != nil {
		return nil, err
	}
	// Tenant gate: board must belong to the caller's company.
	var boardCompany string
	if err := s.Pool.QueryRow(ctx, `SELECT company_id FROM boards WHERE id = $1`, boardID).Scan(&boardCompany); err != nil {
		return nil, ErrBoardNotFound
	}
	if boardCompany != companyID {
		return nil, ErrBoardNotFound
	}
	d.CreatedAt = createdAt.Format(time.RFC3339)
	d.UpdatedAt = updatedAt.Format(time.RFC3339)

	colRows, err := s.Pool.Query(ctx, `
		SELECT id, title, position, created_at
		  FROM board_columns WHERE board_id = $1 ORDER BY position ASC`, boardID)
	if err != nil {
		return nil, err
	}
	defer colRows.Close()
	for colRows.Next() {
		var c BoardColumn
		var cat time.Time
		if err := colRows.Scan(&c.ID, &c.Title, &c.Position, &cat); err != nil {
			return nil, err
		}
		c.CreatedAt = cat.Format(time.RFC3339)
		d.Columns = append(d.Columns, c)
	}
	if err := colRows.Err(); err != nil {
		return nil, err
	}

	cardRows, err := s.Pool.Query(ctx, `
		SELECT c.id, c.column_id, c.title, c.description, c.position,
		       c.assignee_id, c.mentions, c.created_by, c.created_at, c.updated_at,
		       (SELECT COUNT(*)::int FROM board_card_comments cc WHERE cc.card_id = c.id) AS comment_count
		  FROM board_cards c
		 WHERE c.board_id = $1
		 ORDER BY c.column_id, c.position ASC`, boardID)
	if err != nil {
		return nil, err
	}
	defer cardRows.Close()
	for cardRows.Next() {
		var c BoardCard
		var ccat, cuat time.Time
		var mentionsRaw []byte
		if err := cardRows.Scan(&c.ID, &c.ColumnID, &c.Title, &c.Description, &c.Position,
			&c.AssigneeID, &mentionsRaw, &c.CreatedBy, &ccat, &cuat, &c.CommentCount); err != nil {
			return nil, err
		}
		c.BoardID = boardID
		// Node parity: Array.isArray(mentions) ? mentions : [] — the
		// column is JSONB and historical rows may hold a non-array.
		c.Mentions = []string{}
		if len(mentionsRaw) > 0 {
			var parsed []string
			if json.Unmarshal(mentionsRaw, &parsed) == nil {
				c.Mentions = parsed
			}
		}
		c.CreatedAt = ccat.Format(time.RFC3339)
		c.UpdatedAt = cuat.Format(time.RFC3339)
		d.Cards = append(d.Cards, c)
	}
	if err := cardRows.Err(); err != nil {
		return nil, err
	}
	if d.Columns == nil {
		d.Columns = []BoardColumn{}
	}
	if d.Cards == nil {
		d.Cards = []BoardCard{}
	}
	return &d, nil
}
