// Card mutation + comments REST surface (router.ts parity):
//   PATCH  /boards/:bid/cards/:cid            — partial update/move/reorder
//   DELETE /boards/:bid/cards/:cid            — drop (comments cascade)
//   GET    /boards/:bid/cards/:cid/comments   — ordered comment list
//   POST   /boards/:bid/cards/:cid/comments   — append (mentions parsed)
//   DELETE /boards/:bid/cards/:cid/comments/:mid — author-only delete
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// CardPatch is the partial update payload; nil = field untouched.
type CardPatch struct {
	Title       *string
	Description *string
	Position    *int
	AssigneeID  *string // nil = untouched; empty string = clear
	ColumnID    *string
}

// UpdateCard applies a partial patch. Mentions re-parse whenever prose
// changed; kind is card.moved when the column changed, card.updated
// otherwise. Returns {ok, mentions} (mentions nil unless prose changed).
func (s *BoardStore) UpdateCard(ctx context.Context, companyID, userID, boardID, cardID string, p CardPatch) (map[string]any, error) {
	var curTitle string
	var curDesc *string
	var curCol string
	err := s.Pool.QueryRow(ctx, `
		SELECT title, description, column_id FROM board_cards
		 WHERE id = $1 AND board_id = $2 LIMIT 1`, cardID, boardID).
		Scan(&curTitle, &curDesc, &curCol)
	if err != nil {
		return nil, ErrBoardNotFound
	}
	sets := []string{}
	args := []any{}
	// add appends a SET clause; cast (e.g. "::jsonb") attaches to the
	// placeholder, not the value.
	add := func(v any, col string, cast ...string) {
		args = append(args, v)
		c := ""
		if len(cast) > 0 {
			c = cast[0]
		}
		sets = append(sets, fmt.Sprintf(`%s = $%d%s`, col, len(args), c))
	}
	nextTitle, nextDesc := curTitle, curDesc
	columnChanged := false
	if p.Title != nil {
		nextTitle = strings.TrimSpace(*p.Title)
		if len(nextTitle) > 200 {
			nextTitle = nextTitle[:200]
		}
		add(nextTitle, "title")
	}
	if p.Description != nil {
		d := strings.TrimSpace(*p.Description)
		if len(d) > 8000 {
			d = d[:8000]
		}
		if d == "" {
			nextDesc = nil
		} else {
			nextDesc = &d
		}
		add(nextDesc, "description")
	}
	if p.Position != nil {
		add(*p.Position, "position")
	}
	if p.AssigneeID != nil {
		a := strings.TrimSpace(*p.AssigneeID)
		var av *string
		if a != "" {
			av = &a
		}
		add(av, "assignee_id")
	}
	if p.ColumnID != nil {
		newCol := strings.TrimSpace(*p.ColumnID)
		if newCol != curCol {
			var one int
			if err := s.Pool.QueryRow(ctx,
				`SELECT 1 FROM board_columns WHERE id = $1 AND board_id = $2 LIMIT 1`,
				newCol, boardID).Scan(&one); err != nil {
				return nil, ErrColumnNotFound
			}
			columnChanged = true
		}
		add(newCol, "column_id")
	}
	proseChanged := p.Title != nil || p.Description != nil
	var mentions []string
	if proseChanged {
		combined := nextTitle
		if nextDesc != nil {
			combined += "\n" + *nextDesc
		}
		var err error
		mentions, err = ParseMentions(ctx, s.Pool, companyID, combined)
		if err != nil {
			return nil, err
		}
		if mentions == nil {
			mentions = []string{}
		}
		mj, _ := json.Marshal(mentions)
		add(string(mj), "mentions", "::jsonb")
	}
	if len(sets) == 0 {
		return map[string]any{"ok": true, "mentions": nil}, nil
	}
	args = append(args, cardID, boardID)
	if _, err := s.Pool.Exec(ctx, fmt.Sprintf(`
		UPDATE board_cards SET %s, updated_at = NOW()
		 WHERE id = $%d AND board_id = $%d`,
		strings.Join(sets, ", "), len(args)-1, len(args)), args...); err != nil {
		return nil, err
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE boards SET updated_at = NOW() WHERE id = $1`, boardID); err != nil {
		return nil, err
	}
	if s.Redis != nil {
		kind := "card.updated"
		if columnChanged {
			kind = "card.moved"
		}
		var mentionArg any
		if proseChanged {
			mentionArg = mentions
		}
		payload, _ := json.Marshal(map[string]any{
			"type": "board.changed", "companyId": companyID, "kind": kind,
			"boardId": boardID, "cardId": cardID, "actorId": userID,
			"mentions": mentionArg,
		})
		_ = s.Redis.Publish(ctx, "cumora:boards", string(payload))
	}
	var mentionOut any
	if proseChanged {
		mentionOut = mentions
	}
	return map[string]any{"ok": true, "mentions": mentionOut}, nil
}

// DeleteCard drops the card (comments cascade via FK). 404 when absent.
func (s *BoardStore) DeleteCard(ctx context.Context, companyID, userID, boardID, cardID string) error {
	ct, err := s.Pool.Exec(ctx,
		`DELETE FROM board_cards WHERE id = $1 AND board_id = $2`, cardID, boardID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrBoardNotFound
	}
	s.publishBoard(ctx, companyID, "card.deleted", boardID, cardID, "", "", nil, userID)
	return nil
}

// CommentRow is one card comment in API shape.
type CommentRow struct {
	ID        string   `json:"id"`
	AuthorID  string   `json:"authorId"`
	Body      string   `json:"body"`
	Mentions  []string `json:"mentions"`
	CreatedAt string   `json:"createdAt"`
}

// ListComments returns the ordered comment list for a card.
func (s *BoardStore) ListComments(ctx context.Context, companyID, boardID, cardID string) ([]CommentRow, error) {
	if err := s.requireCard(ctx, boardID, cardID); err != nil {
		return nil, err
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT id, author_id, body, mentions, created_at
		  FROM board_card_comments WHERE card_id = $1 ORDER BY created_at ASC`, cardID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CommentRow{}
	for rows.Next() {
		var c CommentRow
		var mentionsRaw []byte
		var createdAt time.Time
		if err := rows.Scan(&c.ID, &c.AuthorID, &c.Body, &mentionsRaw, &createdAt); err != nil {
			return nil, err
		}
		c.Mentions = []string{}
		if len(mentionsRaw) > 0 {
			var parsed []string
			if json.Unmarshal(mentionsRaw, &parsed) == nil {
				c.Mentions = parsed
			}
		}
		c.CreatedAt = createdAt.Format(time.RFC3339)
		out = append(out, c)
	}
	return out, rows.Err()
}

// CreateComment appends a comment; mentions parsed at write time.
func (s *BoardStore) CreateComment(ctx context.Context, companyID, userID, boardID, cardID, body string) (*struct {
	ID       string   `json:"id"`
	Mentions []string `json:"mentions"`
}, error) {
	body = strings.TrimSpace(body)
	if len(body) > 8000 {
		body = body[:8000]
	}
	if body == "" {
		return nil, fmt.Errorf("body required")
	}
	if err := s.requireCard(ctx, boardID, cardID); err != nil {
		return nil, err
	}
	mentions, err := ParseMentions(ctx, s.Pool, companyID, body)
	if err != nil {
		return nil, err
	}
	if mentions == nil {
		mentions = []string{}
	}
	mj, _ := json.Marshal(mentions)
	id := fmt.Sprintf("cmt-%x", time.Now().UnixNano()%0xffffffffffff)
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO board_card_comments (id, card_id, author_id, body, mentions)
		VALUES ($1, $2, $3, $4, $5::jsonb)`, id, cardID, userID, body, string(mj)); err != nil {
		return nil, err
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE board_cards SET updated_at = NOW() WHERE id = $1`, cardID); err != nil {
		return nil, err
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE boards SET updated_at = NOW() WHERE id = $1`, boardID); err != nil {
		return nil, err
	}
	s.publishBoard(ctx, companyID, "comment.created", boardID, cardID, "", id, mentions, userID)
	return &struct {
		ID       string   `json:"id"`
		Mentions []string `json:"mentions"`
	}{ID: id, Mentions: mentions}, nil
}

// DeleteComment is the author-only comment delete.
func (s *BoardStore) DeleteComment(ctx context.Context, companyID, userID, boardID, cardID, commentID string) error {
	ct, err := s.Pool.Exec(ctx,
		`DELETE FROM board_card_comments WHERE id = $1 AND card_id = $2 AND author_id = $3`,
		commentID, cardID, userID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrBoardNotFound
	}
	s.publishBoard(ctx, companyID, "comment.deleted", boardID, cardID, "", commentID, nil, userID)
	return nil
}

func (s *BoardStore) requireCard(ctx context.Context, boardID, cardID string) error {
	var one int
	if err := s.Pool.QueryRow(ctx,
		`SELECT 1 FROM board_cards WHERE id = $1 AND board_id = $2 LIMIT 1`,
		cardID, boardID).Scan(&one); err != nil {
		return ErrBoardNotFound
	}
	return nil
}

// publishBoard is the shared CH_BOARDS board.changed publisher.
func (s *BoardStore) publishBoard(ctx context.Context, companyID, kind, boardID, cardID, columnID, commentID string, mentions []string, actorID string) {
	if s.Redis == nil {
		return
	}
	ev := map[string]any{
		"type": "board.changed", "companyId": companyID, "kind": kind,
		"boardId": boardID, "actorId": actorID,
	}
	if cardID != "" {
		ev["cardId"] = cardID
	}
	if columnID != "" {
		ev["columnId"] = columnID
	}
	if commentID != "" {
		ev["commentId"] = commentID
	}
	if mentions != nil {
		ev["mentions"] = mentions
	}
	payload, _ := json.Marshal(ev)
	_ = s.Redis.Publish(ctx, "cumora:boards", string(payload))
}
