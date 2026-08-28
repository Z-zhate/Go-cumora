// Board and column mutations (router.ts PATCH/DELETE /boards and
// POST/PATCH/DELETE /boards/:id/columns parity).
package api

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// UpdateBoard applies title/description fields; empty patch is a no-op.
func (s *BoardStore) UpdateBoard(ctx context.Context, companyID, userID, boardID string, title, description *string) error {
	sets := []string{}
	args := []any{}
	if title != nil {
		t := strings.TrimSpace(*title)
		if len(t) > 200 {
			t = t[:200]
		}
		args = append(args, t)
		sets = append(sets, fmt.Sprintf("title = $%d", len(args)))
	}
	if description != nil {
		d := strings.TrimSpace(*description)
		if len(d) > 4000 {
			d = d[:4000]
		}
		var v *string
		if d != "" {
			v = &d
		}
		args = append(args, v)
		sets = append(sets, fmt.Sprintf("description = $%d", len(args)))
	}
	if len(sets) == 0 {
		var exists bool
		if err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM boards WHERE id=$1 AND company_id=$2)`, boardID, companyID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrBoardNotFound
		}
		return nil
	}
	args = append(args, boardID, companyID)
	ct, err := s.Pool.Exec(ctx, fmt.Sprintf(
		`UPDATE boards SET %s, updated_at = NOW() WHERE id = $%d AND company_id = $%d`,
		strings.Join(sets, ", "), len(args)-1, len(args)), args...)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrBoardNotFound
	}
	s.publishBoard(ctx, companyID, "board.updated", boardID, "", "", "", nil, userID)
	return nil
}

// DeleteBoard deletes the board; FK cascades remove columns/cards/comments.
func (s *BoardStore) DeleteBoard(ctx context.Context, companyID, userID, boardID string) error {
	ct, err := s.Pool.Exec(ctx, `DELETE FROM boards WHERE id = $1 AND company_id = $2`, boardID, companyID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrBoardNotFound
	}
	s.publishBoard(ctx, companyID, "board.deleted", boardID, "", "", "", nil, userID)
	return nil
}

// CreateColumn appends a column at MAX(position)+1000.
func (s *BoardStore) CreateColumn(ctx context.Context, companyID, userID, boardID, title string) (string, int, error) {
	title = strings.TrimSpace(title)
	if len(title) > 100 {
		title = title[:100]
	}
	if title == "" {
		return "", 0, fmt.Errorf("title required")
	}
	var maxPos *int
	if err := s.Pool.QueryRow(ctx,
		`SELECT MAX(position) FROM board_columns WHERE board_id = $1`, boardID).Scan(&maxPos); err != nil {
		return "", 0, err
	}
	position := 1000
	if maxPos != nil {
		position = *maxPos + 1000
	}
	id := fmt.Sprintf("col-%x", shortIDValue())
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO board_columns (id, board_id, title, position) VALUES ($1,$2,$3,$4)`,
		id, boardID, title, position); err != nil {
		return "", 0, err
	}
	s.publishBoard(ctx, companyID, "column.created", boardID, "", id, "", nil, userID)
	return id, position, nil
}

// UpdateColumn applies title/position fields and validates board ownership.
func (s *BoardStore) UpdateColumn(ctx context.Context, companyID, userID, boardID, columnID string, title *string, position *int) error {
	sets := []string{}
	args := []any{}
	if title != nil {
		t := strings.TrimSpace(*title)
		if len(t) > 100 {
			t = t[:100]
		}
		args = append(args, t)
		sets = append(sets, fmt.Sprintf("title = $%d", len(args)))
	}
	if position != nil {
		args = append(args, *position)
		sets = append(sets, fmt.Sprintf("position = $%d", len(args)))
	}
	if len(sets) == 0 {
		return nil
	}
	args = append(args, columnID, boardID)
	ct, err := s.Pool.Exec(ctx, fmt.Sprintf(
		`UPDATE board_columns SET %s WHERE id = $%d AND board_id = $%d`,
		strings.Join(sets, ", "), len(args)-1, len(args)), args...)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrColumnNotFound
	}
	s.publishBoard(ctx, companyID, "column.updated", boardID, "", columnID, "", nil, userID)
	return nil
}

// DeleteColumn removes a column and its cards through the schema cascade.
func (s *BoardStore) DeleteColumn(ctx context.Context, companyID, userID, boardID, columnID string) error {
	ct, err := s.Pool.Exec(ctx,
		`DELETE FROM board_columns WHERE id = $1 AND board_id = $2`, columnID, boardID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrColumnNotFound
	}
	s.publishBoard(ctx, companyID, "column.deleted", boardID, "", columnID, "", nil, userID)
	return nil
}

func shortIDValue() int64 {
	return time.Now().UnixNano() % 0xffffffffffff
}
