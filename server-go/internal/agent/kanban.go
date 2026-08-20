// cumora kanban — boards (cli.ts cmdBoard parity): ls, show
// (columns + cards snapshot), create (seeded with Todo/Doing/Done).
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// BoardRow is one board in the ls output.
type BoardRow struct {
	ID          string    `json:"id"`
	Title       string    `json:"title"`
	Description *string   `json:"description"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// BoardDetail is the show snapshot.
type BoardDetail struct {
	Board   BoardRow        `json:"board"`
	Columns []BoardColumn   `json:"columns"`
	Cards   []BoardCard     `json:"cards"`
}

// BoardColumn is one kanban column.
type BoardColumn struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Position int    `json:"position"`
}

// BoardCard is one card (show view).
type BoardCard struct {
	ID         string   `json:"id"`
	ColumnID   string   `json:"column_id"`
	Title      string   `json:"title"`
	AssigneeID *string  `json:"assignee_id"`
	Mentions   []string `json:"mentions"`
	Position   int      `json:"position"`
}

// BoardList lists the company's boards, updated-desc.
func (s *Store) BoardList(ctx context.Context, companyID string) ([]BoardRow, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id, title, description, updated_at FROM boards
		 WHERE company_id = $1 ORDER BY updated_at DESC`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BoardRow
	for rows.Next() {
		var r BoardRow
		if err := rows.Scan(&r.ID, &r.Title, &r.Description, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// BoardShow returns the board + columns + cards snapshot; ErrBoardNotFound
// when the board doesn't exist in the company (tenant-scoped).
func (s *Store) BoardShow(ctx context.Context, companyID, boardID string) (*BoardDetail, error) {
	var b BoardRow
	err := s.Pool.QueryRow(ctx,
		`SELECT id, title, description, updated_at FROM boards WHERE id = $1 AND company_id = $2 LIMIT 1`,
		boardID, companyID).Scan(&b.ID, &b.Title, &b.Description, &b.UpdatedAt)
	if err != nil {
		if err.Error() == "no rows in result set" {
			return nil, fmt.Errorf("board %s not found", boardID)
		}
		return nil, err
	}
	detail := &BoardDetail{Board: b}

	colRows, err := s.Pool.Query(ctx,
		`SELECT id, title, position FROM board_columns WHERE board_id = $1 ORDER BY position ASC`, boardID)
	if err != nil {
		return nil, err
	}
	defer colRows.Close()
	for colRows.Next() {
		var c BoardColumn
		if err := colRows.Scan(&c.ID, &c.Title, &c.Position); err != nil {
			return nil, err
		}
		detail.Columns = append(detail.Columns, c)
	}
	if err := colRows.Err(); err != nil {
		return nil, err
	}

	cardRows, err := s.Pool.Query(ctx, `
		SELECT id, column_id, title, assignee_id, COALESCE(mentions, '[]'::jsonb), position
		  FROM board_cards WHERE board_id = $1 ORDER BY column_id, position ASC`, boardID)
	if err != nil {
		return nil, err
	}
	defer cardRows.Close()
	for cardRows.Next() {
		var c BoardCard
		var mentions json.RawMessage
		if err := cardRows.Scan(&c.ID, &c.ColumnID, &c.Title, &c.AssigneeID, &mentions, &c.Position); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(mentions, &c.Mentions)
		detail.Cards = append(detail.Cards, c)
	}
	return detail, cardRows.Err()
}

// BoardCreate creates a board with the standard Todo/Doing/Done columns
// (one transaction) and publishes CH_BOARDS.
func (s *Store) BoardCreate(ctx context.Context, r RedisAccess, me, companyID, title, description string) (string, error) {
	title = title[:min200(title)]
	id := "board-" + shortID()
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `
		INSERT INTO boards (id, company_id, title, description, created_by) VALUES ($1, $2, $3, $4, $5)`,
		id, companyID, title, nilIfEmpty(description), me); err != nil {
		return "", err
	}
	for i, seed := range []string{"Todo", "Doing", "Done"} {
		if _, err := tx.Exec(ctx, `
			INSERT INTO board_columns (id, board_id, title, position) VALUES ($1, $2, $3, $4)`,
			"col-"+shortID(), id, seed, (i+1)*1000); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	payload, _ := json.Marshal(map[string]any{
		"type": "board.cli", "kind": "board.created",
		"companyId": companyID, "boardId": id, "actorId": me,
	})
	_ = r.Publish(ctx, "cumora:boards", string(payload))
	return id, nil
}


func (s *Store) BoardRename(ctx context.Context, companyID, boardID, title, description string) error {
	title = title[:min200(title)]
	_, err := s.Pool.Exec(ctx,
		`UPDATE boards SET title=$3, description=NULLIF($4, ''), updated_at=NOW() WHERE id=$1 AND company_id=$2`,
		boardID, companyID, title, description)
	return err
}

// Columns returns the columns of a board (id, title, position, card count).
func (s *Store) Columns(ctx context.Context, companyID, boardID string) ([]BoardColumn, error) {
	rows, err := s.Pool.Query(ctx,
		`SELECT c.id, c.title, c.position, COALESCE((SELECT COUNT(*) FROM board_cards WHERE column_id = c.id), 0)
		 FROM board_columns c JOIN boards b ON b.id = c.board_id
		 WHERE b.id = $1 AND b.company_id = $2
		 ORDER BY c.position ASC`, boardID, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BoardColumn
	for rows.Next() {
		var c BoardColumn
		var count int
		if err := rows.Scan(&c.ID, &c.Title, &c.Position, &count); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// AddColumn appends a new column to an existing board.
func (s *Store) AddColumn(ctx context.Context, companyID, boardID, title string) (string, error) {
	title = title[:min200(title)]
	id := "col-" + shortID()
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO board_columns (id, board_id, title, position)
		SELECT $1, $2, $3, COALESCE((SELECT MAX(position) FROM board_columns WHERE board_id = $2), 0) + 1000
		 WHERE EXISTS (SELECT 1 FROM boards WHERE id = $2 AND company_id = $4)`,
		id, boardID, title, companyID)
	if err != nil {
		return "", err
	}
	return id, nil
}

// DeleteColumn removes a column (and its cards) from a board.
func (s *Store) DeleteColumn(ctx context.Context, companyID, boardID, columnID string) (int64, error) {
	tag, err := s.Pool.Exec(ctx,
		`DELETE FROM board_cards WHERE column_id = $1 AND board_id IN (SELECT id FROM boards WHERE id = $2 AND company_id = $3)`,
		columnID, boardID, companyID)
	if err != nil {
		return 0, err
	}
	_, err = s.Pool.Exec(ctx,
		`DELETE FROM board_columns WHERE id = $1 AND board_id IN (SELECT id FROM boards WHERE id = $2 AND company_id = $3)`,
		columnID, boardID, companyID)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// DeleteBoard removes a board and its columns + cards in one transaction.
func (s *Store) DeleteBoard(ctx context.Context, companyID, boardID string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `DELETE FROM boards WHERE id = $1 AND company_id = $2`, boardID, companyID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("board %s not found", boardID)
	}
	return tx.Commit(ctx)
}

// Kanban renders ls / show / create / rename / columns / add-column /
// delete-column / delete (cli.ts cmdBoard parity).
func Kanban(ctx context.Context, s *Store, r RedisAccess, me, companyID, op, arg1, arg2 string, asJSON bool) (string, error) {
	switch op {
	case "", "ls", "list":
		rows, err := s.BoardList(ctx, companyID)
		if err != nil {
			return "", err
		}
		if asJSON {
			out, _ := json.MarshalIndent(rows, "", "  ")
			return string(out), nil
		}
		if len(rows) == 0 {
			return "(no boards in this workspace)", nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%d board(s):\n\n", len(rows))
		for _, board := range rows {
			id := board.ID
			if len(id) > 20 {
				id = id[:20]
			}
			if len(id) < 20 {
				id += strings.Repeat(" ", 20-len(id))
			}
			fmt.Fprintf(&b, "  %s %s\n", id, board.Title)
		}
		return b.String(), nil
	case "show", "view":
		if arg1 == "" {
			return "", fmt.Errorf("usage: kanban show <board_id>")
		}
		detail, err := s.BoardShow(ctx, companyID, arg1)
		if err != nil {
			return "", err
		}
		if asJSON {
			out, _ := json.MarshalIndent(detail, "", "  ")
			return string(out), nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "# %s  (%s)\n", detail.Board.Title, detail.Board.ID)
		if detail.Board.Description != nil && *detail.Board.Description != "" {
			b.WriteString(*detail.Board.Description)
		}
		byCol := map[string][]BoardCard{}
		for _, c := range detail.Cards {
			byCol[c.ColumnID] = append(byCol[c.ColumnID], c)
		}
		for _, col := range detail.Columns {
			list := byCol[col.ID]
			fmt.Fprintf(&b, "\n## %s  (%s)  · %d card(s)\n", col.Title, col.ID, len(list))
			for _, c := range list {
				who := "(unassigned)"
				if c.AssigneeID != nil {
					who = "@" + *c.AssigneeID
				}
				id := c.ID
				if len(id) > 20 {
					id = id[:20]
				}
				whoPadded := who
				if len(whoPadded) < 16 {
					whoPadded += strings.Repeat(" ", 16-len(whoPadded))
				}
				line := fmt.Sprintf("  - %-20s %s %s", id, whoPadded, c.Title)
				if len(c.Mentions) > 0 {
					mentions := make([]string, 0, len(c.Mentions))
					for _, m := range c.Mentions {
						mentions = append(mentions, "@"+m)
					}
					line += "  · mentions: " + strings.Join(mentions, " ")
				}
				b.WriteString(line + "\n")
			}
		}
		return b.String(), nil
	case "create", "new":
		title := arg1
		if title == "" {
			return "", fmt.Errorf("usage: kanban create \"<title>\" [--description \"...\"]")
		}
		id, err := s.BoardCreate(ctx, r, me, companyID, title, "")
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("created board %s: %s", id, title), nil
	case "rename":
		if arg1 == "" || arg2 == "" {
			return "", fmt.Errorf("usage: kanban rename <board_id> <new_title>")
		}
		if err := s.BoardRename(ctx, companyID, arg1, arg2, ""); err != nil {
			return "", err
		}
		return fmt.Sprintf("renamed board %s: %s", arg1, arg2), nil
	case "columns":
		if arg1 == "" {
			return "", fmt.Errorf("usage: kanban columns <board_id>")
		}
		cols, err := s.Columns(ctx, companyID, arg1)
		if err != nil {
			return "", err
		}
		if asJSON {
			out, _ := json.MarshalIndent(cols, "", "  ")
			return string(out), nil
		}
		if len(cols) == 0 {
			return "(no columns)", nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%d column(s):\n", len(cols))
		for _, c := range cols {
			fmt.Fprintf(&b, "  %s  %s\n", c.ID, c.Title)
		}
		return b.String(), nil
	case "add-column":
		if arg1 == "" || arg2 == "" {
			return "", fmt.Errorf("usage: kanban add-column <board_id> <title>")
		}
		id, err := s.AddColumn(ctx, companyID, arg1, arg2)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("added column %s to %s: %s", id, arg1, arg2), nil
	case "delete-column":
		if arg1 == "" || arg2 == "" {
			return "", fmt.Errorf("usage: kanban delete-column <board_id> <column_id>")
		}
		_, err := s.DeleteColumn(ctx, companyID, arg1, arg2)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("deleted column %s from %s", arg2, arg1), nil
	case "delete":
		if arg1 == "" {
			return "", fmt.Errorf("usage: kanban delete <board_id>")
		}
		if err := s.DeleteBoard(ctx, companyID, arg1); err != nil {
			return "", err
		}
		return fmt.Sprintf("deleted board %s", arg1), nil
	default:
		return "", fmt.Errorf("unknown kanban op: %s", op)
	}
}
