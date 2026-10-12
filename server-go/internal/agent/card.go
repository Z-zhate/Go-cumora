// cgpool card — board cards (cli.ts cmdCard parity): ls, show (with
// comments), add (tenant-scoped, position-append, mentions extraction,
// CH_BOARDS publish + mention wakes), claim (assign to self).
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

var mentionRe = regexp.MustCompile(`@([a-zA-Z0-9_-]+)`)

// CardRow is the ls row.
type CardRow struct {
	ID         string   `json:"id"`
	ColumnID   string   `json:"column_id"`
	Title      string   `json:"title"`
	AssigneeID *string  `json:"assignee_id"`
	Mentions   []string `json:"mentions"`
}

// CardDetail is the show snapshot.
type CardDetail struct {
	ID          string        `json:"id"`
	BoardID     string        `json:"board_id"`
	ColumnID    string        `json:"column_id"`
	Title       string        `json:"title"`
	Description *string       `json:"description"`
	AssigneeID  *string       `json:"assignee_id"`
	Mentions    []string      `json:"mentions"`
	CreatedBy   string        `json:"created_by"`
	CreatedAt   time.Time     `json:"created_at"`
	UpdatedAt   time.Time     `json:"updated_at"`
	Comments    []CardComment `json:"comments"`
}

// CardComment is one comment on a card.
type CardComment struct {
	ID        string    `json:"id"`
	AuthorID  string    `json:"author_id"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

// ResolveCardBoard verifies a card exists in the tenant; returns its
// board + column ids (nil when missing/cross-tenant).
func (s *Store) ResolveCardBoard(ctx context.Context, companyID, cardID string) (boardID, columnID string, ok bool, err error) {
	err = s.Pool.QueryRow(ctx, `
		SELECT c.board_id, c.column_id FROM board_cards c
		 JOIN boards b ON b.id = c.board_id
		WHERE c.id = $1 AND b.company_id = $2 LIMIT 1`,
		cardID, companyID).Scan(&boardID, &columnID)
	if err != nil {
		if err.Error() == "no rows in result set" {
			return "", "", false, nil
		}
		return "", "", false, err
	}
	return boardID, columnID, true, nil
}

// BoardCards lists a board's cards (tenant-scoped).
func (s *Store) BoardCards(ctx context.Context, companyID, boardID string) ([]CardRow, error) {
	var exists string
	err := s.Pool.QueryRow(ctx,
		`SELECT company_id FROM boards WHERE id = $1 LIMIT 1`, boardID).Scan(&exists)
	if err != nil {
		if err.Error() == "no rows in result set" {
			return nil, fmt.Errorf("board %s not found", boardID)
		}
		return nil, err
	}
	if exists != companyID {
		return nil, fmt.Errorf("board %s not found", boardID)
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT id, column_id, title, assignee_id, COALESCE(mentions, '[]'::jsonb)
		  FROM board_cards WHERE board_id = $1 ORDER BY column_id, position ASC`, boardID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CardRow
	for rows.Next() {
		var c CardRow
		var mentions json.RawMessage
		if err := rows.Scan(&c.ID, &c.ColumnID, &c.Title, &c.AssigneeID, &mentions); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(mentions, &c.Mentions)
		out = append(out, c)
	}
	return out, rows.Err()
}

// CardShow returns the card + comments (tenant-scoped).
func (s *Store) CardShow(ctx context.Context, companyID, cardID string) (*CardDetail, error) {
	var c CardDetail
	var mentions json.RawMessage
	var company string
	err := s.Pool.QueryRow(ctx, `
		SELECT c.id, c.board_id, c.column_id, c.title, c.description,
		       c.assignee_id, c.mentions, c.created_by, c.created_at, c.updated_at,
		       b.company_id
		  FROM board_cards c JOIN boards b ON b.id = c.board_id
		 WHERE c.id = $1 LIMIT 1`, cardID).Scan(
		&c.ID, &c.BoardID, &c.ColumnID, &c.Title, &c.Description,
		&c.AssigneeID, &mentions, &c.CreatedBy, &c.CreatedAt, &c.UpdatedAt, &company)
	if err != nil {
		if err.Error() == "no rows in result set" {
			return nil, fmt.Errorf("card %s not found", cardID)
		}
		return nil, err
	}
	if company != companyID {
		return nil, fmt.Errorf("card %s not found", cardID)
	}
	_ = json.Unmarshal(mentions, &c.Mentions)

	rows, err := s.Pool.Query(ctx, `
		SELECT id, author_id, body, created_at FROM board_card_comments
		 WHERE card_id = $1 ORDER BY created_at ASC`, cardID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var cm CardComment
		if err := rows.Scan(&cm.ID, &cm.AuthorID, &cm.Body, &cm.CreatedAt); err != nil {
			return nil, err
		}
		c.Comments = append(c.Comments, cm)
	}
	return &c, rows.Err()
}

// CardAdd creates a card (tenant-scoped board + column validation,
// position append, mentions extraction). Mentions are published and
// (when a sink is provided) woken.
func (s *Store) CardAdd(ctx context.Context, r RedisAccess, sink WakeSink, me, companyID, boardID, title, columnID, description, assignee string) (string, error) {
	if title == "" || columnID == "" {
		return "", fmt.Errorf("usage: card add <board_id> \"<title>\" --column <col_id>")
	}
	var company string
	if err := s.Pool.QueryRow(ctx,
		`SELECT company_id FROM boards WHERE id = $1 LIMIT 1`, boardID).Scan(&company); err != nil {
		return "", fmt.Errorf("board %s not found", boardID)
	}
	if company != companyID {
		return "", fmt.Errorf("board %s not found", boardID)
	}
	var colExists string
	if err := s.Pool.QueryRow(ctx,
		`SELECT id FROM board_columns WHERE id = $1 AND board_id = $2 LIMIT 1`,
		columnID, boardID).Scan(&colExists); err != nil {
		return "", fmt.Errorf("column %s not in board %s", columnID, boardID)
	}

	var maxPos int
	_ = s.Pool.QueryRow(ctx,
		`SELECT COALESCE(MAX(position), 0) FROM board_cards WHERE column_id = $1`, columnID).Scan(&maxPos)
	position := maxPos + 1000

	mentions := ExtractMentions(title + "\n" + description)
	id := "card-" + shortID()
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO board_cards
		  (id, board_id, column_id, title, description, position, assignee_id, mentions, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9)`,
		id, boardID, columnID, title[:min200(title)], nilIfEmpty(description), position,
		nilIfEmpty(assignee), jsonArrayMany(mentions), me)
	if err != nil {
		return "", err
	}
	_, _ = s.Pool.Exec(ctx, `UPDATE boards SET updated_at = NOW() WHERE id = $1`, boardID)
	// CH_BOARDS card.created.
	payload, _ := json.Marshal(map[string]any{
		"type": "board.changed", "kind": "card.created",
		"companyId": companyID, "boardId": boardID, "cardId": id,
		"columnId": columnID, "mentions": mentions, "actorId": me,
	})
	_ = r.Publish(ctx, "cgpool:boards", string(payload))
	// Wake mentioned agents (best-effort).
	if sink != nil {
		wake := map[string]bool{}
		for _, m := range mentions {
			wake[m] = true
		}
		if assignee != "" && assignee != me {
			wake[assignee] = true
		}
		for m := range wake {
			_ = sink.Wake(ctx, m, "card.mention", boardID, nil, "")
		}
	}
	return id, nil
}

// CardClaim assigns the card to the caller (the only real claim — a
// shared deliverable on the board).
func (s *Store) CardClaim(ctx context.Context, r RedisAccess, me, companyID, cardID string) (string, error) {
	tag, err := s.Pool.Exec(ctx, `
		UPDATE board_cards SET assignee_id = $1
		 WHERE id = $2 AND board_id IN (SELECT id FROM boards WHERE company_id = $3)`,
		me, cardID, companyID)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() == 0 {
		return "", fmt.Errorf("card %s not found", cardID)
	}
	s.publishCardChanged(ctx, r, companyID, "card.updated", cardID, me)
	return cardID, nil
}

// ExtractMentions pulls @agent tokens from text (participant validation
// happens at the call site in the full CLI; here it's a syntactic pass).
func ExtractMentions(text string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range mentionRe.FindAllStringSubmatch(text, -1) {
		id := m[1]
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// Card renders ls/show (text or JSON).
func Card(ctx context.Context, s *Store, r RedisAccess, sink WakeSink, me, companyID, op, arg1, arg2 string, asJSON bool) (string, error) {
	switch op {
	case "ls", "list":
		rows, err := s.BoardCards(ctx, companyID, arg1)
		if err != nil {
			return "", err
		}
		if asJSON {
			out, _ := json.MarshalIndent(rows, "", "  ")
			return string(out), nil
		}
		if len(rows) == 0 {
			return "(no cards)", nil
		}
		var b strings.Builder
		for _, c := range rows {
			who := "(unassigned)"
			if c.AssigneeID != nil {
				who = "@" + *c.AssigneeID
			}
			id := c.ID
			if len(id) > 20 {
				id = id[:20]
			}
			col := c.ColumnID
			if len(col) > 16 {
				col = col[:16]
			}
			whoPadded := who
			if len(whoPadded) < 16 {
				whoPadded += strings.Repeat(" ", 16-len(whoPadded))
			}
			fmt.Fprintf(&b, "  %-20s [%-16s] %s %s\n", id, col, whoPadded, c.Title)
		}
		return b.String(), nil
	case "show":
		c, err := s.CardShow(ctx, companyID, arg1)
		if err != nil {
			return "", err
		}
		if asJSON {
			out, _ := json.MarshalIndent(c, "", "  ")
			return string(out), nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "# %s  (%s)\n  board:    %s\n  column:   %s\n  assignee: %s\n  created:  %s  by %s",
			c.Title, c.ID, c.BoardID, c.ColumnID, strOr(c.AssigneeID, "(unassigned)"),
			c.CreatedAt.Format("2006-01-02 15:04"), c.CreatedBy)
		if len(c.Mentions) > 0 {
			ms := make([]string, 0, len(c.Mentions))
			for _, m := range c.Mentions {
				ms = append(ms, "@"+m)
			}
			fmt.Fprintf(&b, "\n  mentions: %s", strings.Join(ms, " "))
		}
		if c.Description != nil && *c.Description != "" {
			fmt.Fprintf(&b, "\n\n%s", *c.Description)
		}
		if len(c.Comments) > 0 {
			fmt.Fprintf(&b, "\n\n--- %d comment(s) ---", len(c.Comments))
			for _, cm := range c.Comments {
				fmt.Fprintf(&b, "\n  %s  %s: %s", cm.CreatedAt.Format("2006-01-02 15:04"), cm.AuthorID, cm.Body)
			}
		}
		return b.String(), nil
	case "add", "create":
		// The CLI shell (climain.go) intercepts `card add` so it can parse
		// --column / --description / --assign; from here it's a hard error
		// to keep the (board, title, column) tuple correct.
		return "", fmt.Errorf("card add must be invoked through the CLI shell (climain.go: cliCardAdd)")
	case "claim":
		id, err := s.CardClaim(ctx, r, me, companyID, arg1)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("claimed card %s — you are now the assignee", id), nil
	case "move":
		if arg1 == "" || arg2 == "" {
			return "", fmt.Errorf("usage: card move <card_id> <to_column_id>")
		}
		if err := s.CardMove(ctx, r, me, companyID, arg1, arg2); err != nil {
			return "", err
		}
		return fmt.Sprintf("moved card %s to column %s", arg1, arg2), nil
	case "assign":
		if arg1 == "" {
			return "", fmt.Errorf("usage: card assign <card_id> <participant_id|null>")
		}
		if err := s.CardAssign(ctx, r, me, companyID, arg1, arg2); err != nil {
			return "", err
		}
		return fmt.Sprintf("assigned card %s to %s", arg1, strOr(&arg2, "(unassigned)")), nil
	case "rename", "edit":
		if arg1 == "" || arg2 == "" {
			return "", fmt.Errorf("usage: card %s <card_id> <new_title>", op)
		}
		if err := s.CardRename(ctx, r, me, companyID, arg1, arg2, nil); err != nil {
			return "", err
		}
		return fmt.Sprintf("renamed card %s: %s", arg1, arg2), nil
	case "comment":
		if arg1 == "" || arg2 == "" {
			return "", fmt.Errorf("usage: card comment <card_id> <body>")
		}
		id, err := s.CardComment(ctx, r, sink, me, companyID, arg1, arg2)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("commented %s on card %s", id, arg1), nil
	case "delete-comment", "rm-comment":
		if arg1 == "" || arg2 == "" {
			return "", fmt.Errorf("usage: card %s <card_id> <comment_id>", op)
		}
		if err := s.CardDeleteComment(ctx, r, companyID, arg1, arg2, me); err != nil {
			return "", err
		}
		return fmt.Sprintf("deleted comment %s", arg2), nil
	case "delete", "rm":
		if arg1 == "" {
			return "", fmt.Errorf("usage: card %s <card_id>", op)
		}
		if err := s.CardDelete(ctx, r, me, companyID, arg1); err != nil {
			return "", err
		}
		return fmt.Sprintf("deleted card %s", arg1), nil
	default:
		return "", fmt.Errorf("unknown card op: %s", op)
	}
}

// CardMove shifts a card to another column in the same board.
func (s *Store) CardMove(ctx context.Context, r RedisAccess, me, companyID, cardID, toColumnID string) error {
	tag, err := s.Pool.Exec(ctx,
		`UPDATE board_cards SET column_id=$3, updated_at=NOW()
		 WHERE id=$1 AND board_id IN (SELECT id FROM boards WHERE company_id=$2)`,
		cardID, companyID, toColumnID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("card %s not found in this workspace", cardID)
	}
	s.publishCardChanged(ctx, r, companyID, "card.moved", cardID, me)
	return nil
}

// CardAssign (re)assigns a card to a participant (or unsets).
func (s *Store) CardAssign(ctx context.Context, r RedisAccess, me, companyID, cardID, assigneeID string) error {
	var assignee any
	if assigneeID != "" && assigneeID != "null" {
		assignee = assigneeID
	}
	tag, err := s.Pool.Exec(ctx,
		`UPDATE board_cards SET assignee_id=$3, updated_at=NOW()
		 WHERE id=$1 AND board_id IN (SELECT id FROM boards WHERE company_id=$2)`,
		cardID, companyID, assignee)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("card %s not found in this workspace", cardID)
	}
	s.publishCardChanged(ctx, r, companyID, "card.updated", cardID, me)
	return nil
}

// CardRename edits a card's title (description handling omitted in CLI).
func (s *Store) CardRename(ctx context.Context, r RedisAccess, me, companyID, cardID, title string, description *string) error {
	title = title[:min200(title)]
	if description != nil {
		if _, err := s.Pool.Exec(ctx,
			`UPDATE board_cards SET title=$3, description=NULLIF($4, ''), updated_at=NOW()
			 WHERE id=$1 AND board_id IN (SELECT id FROM boards WHERE company_id=$2)`,
			cardID, companyID, title, *description); err != nil {
			return err
		}
		s.publishCardChanged(ctx, r, companyID, "card.updated", cardID, me)
		return nil
	}
	if _, err := s.Pool.Exec(ctx,
		`UPDATE board_cards SET title=$3, updated_at=NOW()
		 WHERE id=$1 AND board_id IN (SELECT id FROM boards WHERE company_id=$2)`,
		cardID, companyID, title); err != nil {
		return err
	}
	s.publishCardChanged(ctx, r, companyID, "card.updated", cardID, me)
	return nil
}

// CardComment appends a Markdown comment (mention extraction handled
// at the call site).
func (s *Store) CardComment(ctx context.Context, r RedisAccess, sink WakeSink, me, companyID, cardID, body string) (string, error) {
	if body == "" {
		return "", fmt.Errorf("comment body required")
	}
	id := "comment-" + shortID()
	var boardID string
	if err := s.Pool.QueryRow(ctx, `SELECT board_id FROM board_cards WHERE id=$1`, cardID).Scan(&boardID); err != nil {
		return "", fmt.Errorf("card %s not found", cardID)
	}
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO board_card_comments (id, card_id, author_id, body)
		SELECT $1, $2, $3, $4
		 WHERE EXISTS (SELECT 1 FROM board_cards WHERE id = $2
		               AND board_id IN (SELECT id FROM boards WHERE company_id = $5))`,
		id, cardID, me, body, companyID); err != nil {
		return "", err
	}
	if sink != nil {
		for _, m := range ExtractMentions(body) {
			// Mention wakes will be carried by the kanban / agenda
			// fan-out later; for now we only publish the event.
			_ = m
		}
	}
	payload, _ := json.Marshal(map[string]any{
		"type": "board.changed", "kind": "card.comment.created",
		"companyId": companyID, "boardId": boardID, "cardId": cardID, "commentId": id, "actorId": me,
	})
	_ = r.Publish(ctx, "cgpool:boards", string(payload))
	return id, nil
}
// publishCardChanged notifies cgpool:boards so connected clients refetch.
// front-end only listens to "board.changed" (boards.ts applyEvent).
func (s *Store) publishCardChanged(ctx context.Context, r RedisAccess, companyID, kind, cardID, me string) {
	if r == nil {
		return
	}
	var boardID string
	_ = s.Pool.QueryRow(ctx, `SELECT board_id FROM board_cards WHERE id=$1`, cardID).Scan(&boardID)
	if boardID == "" {
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"type": "board.changed", "companyId": companyID, "kind": kind,
		"boardId": boardID, "cardId": cardID, "actorId": me,
	})
	_ = r.Publish(ctx, "cgpool:boards", string(payload))
}

// CardDeleteComment removes a comment by its author.
func (s *Store) CardDeleteComment(ctx context.Context, r RedisAccess, companyID, cardID, commentID, me string) error {
	tag, err := s.Pool.Exec(ctx, `
		DELETE FROM board_card_comments
		 WHERE id = $1 AND author_id = $3 AND card_id = $2
		   AND card_id IN (SELECT id FROM board_cards
		     WHERE board_id IN (SELECT id FROM boards WHERE company_id = $4))`,
		commentID, cardID, me, companyID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("comment %s not found or not yours", commentID)
	}
	s.publishCardChanged(ctx, r, companyID, "card.comment.deleted", cardID, me)
	return nil
}

// CardDelete removes a card (cascades comments).
func (s *Store) CardDelete(ctx context.Context, r RedisAccess, me, companyID, cardID string) error {
	var boardID string
	_ = s.Pool.QueryRow(ctx, `SELECT board_id FROM board_cards WHERE id=$1`, cardID).Scan(&boardID)
	tag, err := s.Pool.Exec(ctx,
		`DELETE FROM board_cards WHERE id=$1 AND board_id IN (SELECT id FROM boards WHERE company_id=$2)`,
		cardID, companyID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("card %s not found in this workspace", cardID)
	}
	if r != nil && boardID != "" {
		payload, _ := json.Marshal(map[string]any{
			"type": "board.changed", "companyId": companyID, "kind": "card.deleted",
			"boardId": boardID, "cardId": cardID, "actorId": me,
		})
		_ = r.Publish(ctx, "cgpool:boards", string(payload))
	}
	return nil
}
func strOr(p *string, def string) string {
	if p == nil || *p == "" {
		return def
	}
	return *p
}

func jsonArrayMany(ids []string) string {
	if len(ids) == 0 {
		return "[]"
	}
	out, _ := json.Marshal(ids)
	return string(out)
}
