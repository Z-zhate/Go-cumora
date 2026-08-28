package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func seedBoardFixture(t *testing.T, s *Store, ctx context.Context) (agentID, companyID string) {
	t.Helper()
	agentID, companyID = seedMemoryFixture(t, s, ctx)
	return agentID, companyID
}

func TestKanbanCreateListShow(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, companyID := seedBoardFixture(t, s, ctx)

	// Create.
	id, err := s.BoardCreate(ctx, r, agentID, companyID, "Sprint 42", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(id, "board-") {
		t.Fatalf("board id: %q", id)
	}
	// Default columns.
	detail, err := s.BoardShow(ctx, companyID, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Columns) != 3 || detail.Columns[0].Title != "Todo" || detail.Columns[2].Title != "Done" {
		t.Fatalf("default columns: %+v", detail.Columns)
	}
	// Add a card into Todo so show renders it.
	colID := detail.Columns[0].ID
	_, err = s.Pool.Exec(ctx, `
		INSERT INTO board_cards (id, board_id, column_id, title, position, mentions, created_by)
		VALUES ($1, $2, $3, $4, 1000, '["agent-x"]'::jsonb, $5)`,
		"card-"+shortID(), id, colID, "ship the thing", agentID)
	if err != nil {
		t.Fatal(err)
	}

	// ls text.
	out, err := Kanban(ctx, s, r, agentID, companyID, "ls", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "1 board(s):") || !strings.Contains(out, "Sprint 42") {
		t.Fatalf("ls: %q", out)
	}
	// show text: card + mentions.
	out, err = Kanban(ctx, s, r, agentID, companyID, "show", id, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "# Sprint 42") || !strings.Contains(out, "ship the thing") ||
		!strings.Contains(out, "mentions: @agent-x") {
		t.Fatalf("show: %q", out)
	}
	// show JSON.
	out, err = Kanban(ctx, s, r, agentID, companyID, "show", id, "", true)
	if err != nil {
		t.Fatal(err)
	}
	var parsed BoardDetail
	if err := json.Unmarshal([]byte(out), &parsed); err != nil || len(parsed.Cards) != 1 {
		t.Fatalf("json: %v %+v", err, parsed)
	}

	// Tenant isolation: another company can't see this board.
	otherID, _ := seedBoardFixture(t, s, ctx)
	if _, err := Kanban(ctx, s, r, agentID, otherID, "show", id, "", false); err == nil {
		t.Fatal("cross-tenant show must fail")
	}
}

func TestKanbanRenameColumnsAddDelete(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, companyID := seedBoardFixture(t, s, ctx)

	id, err := s.BoardCreate(ctx, r, agentID, companyID, "Ops", "")
	if err != nil {
		t.Fatal(err)
	}

	// rename.
	out, err := Kanban(ctx, s, r, agentID, companyID, "rename", id, "Ops v2", false)
	if err != nil || !strings.Contains(out, "Ops v2") {
		t.Fatalf("rename: %v %q", err, out)
	}

	// add-column.
	out, err = Kanban(ctx, s, r, agentID, companyID, "add-column", id, "Review", false)
	if err != nil || !strings.Contains(out, "added column") {
		t.Fatalf("add-column: %v %q", err, out)
	}

	// columns listing.
	out, err = Kanban(ctx, s, r, agentID, companyID, "columns", id, "", false)
	if err != nil || !strings.Contains(out, "Review") || !strings.Contains(out, "Todo") {
		t.Fatalf("columns: %v %q", err, out)
	}

	// delete-column on the new one (the others survive).
	detail, _ := s.BoardShow(ctx, companyID, id)
	var reviewID string
	for _, c := range detail.Columns {
		if c.Title == "Review" {
			reviewID = c.ID
		}
	}
	if reviewID == "" {
		t.Fatal("review column missing")
	}
	out, err = Kanban(ctx, s, r, agentID, companyID, "delete-column", id, reviewID, false)
	if err != nil || !strings.Contains(out, "deleted column") {
		t.Fatalf("delete-column: %v %q", err, out)
	}
	detail2, _ := s.BoardShow(ctx, companyID, id)
	for _, c := range detail2.Columns {
		if c.ID == reviewID {
			t.Fatalf("review column still present: %+v", c)
		}
	}

	// delete board.
	out, err = Kanban(ctx, s, r, agentID, companyID, "delete", id, "", false)
	if err != nil || !strings.Contains(out, "deleted board") {
		t.Fatalf("delete board: %v %q", err, out)
	}
	if _, err := s.BoardShow(ctx, companyID, id); err == nil {
		t.Fatal("board still exists after delete")
	}
}
