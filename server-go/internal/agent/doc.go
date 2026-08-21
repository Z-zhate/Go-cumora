// cumora doc — ls + create with tenant-scoped anti-duplicate claims
// (cli.ts cmdDoc parity). create dedups by normalized title: an
// in-flight peer claim or a same-title doc created in the last 15
// minutes → HELD (exit 2) unless --force is armed by a prior hold.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/cuczhangyi/go-cumora/server-go/internal/document"
	"time"
)

// DocumentRow is one doc in the ls output.
type DocumentRow struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	CreatedBy string    `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// DocList lists the company's documents, newest-first, capped at 200.
func (s *Store) DocList(ctx context.Context, companyID string) ([]DocumentRow, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id, title, created_by, created_at, updated_at FROM documents
		 WHERE company_id = $1 ORDER BY updated_at DESC LIMIT 200`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DocumentRow
	for rows.Next() {
		var r DocumentRow
		if err := rows.Scan(&r.ID, &r.Title, &r.CreatedBy, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DocCreateResult is the outcome: either created or held.
type DocCreateResult struct {
	DocID  string
	Title  string
	Held   bool   // exit-code-2 outcome (duplicate work)
	Reason string // held reason
}

// DocCreate creates a document under the tenant-scoped worklog claim,
// with the 15-minute same-title duplicate gate. --force only works when
// armed by a prior HELD (consumes the doc-create hold token).
func DocCreate(ctx context.Context, s *Store, rooms *document.Manager, r RedisAccess, me, companyID, title, body string, force bool) (*DocCreateResult, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		title = "Untitled"
	}
	norm := NormalizeWorkSubject(title)
	scopeKey := "tenant:" + companyID

	// In-flight claim: a peer is already creating this doc.
	claim, err := ClaimWork(ctx, r, scopeKey, me, "doc-create", title, 5*time.Minute)
	if err != nil {
		return nil, err
	}
	if !claim.Accepted {
		return &DocCreateResult{Held: true, Reason: duplicateWorkMessage(claim.Existing)}, nil
	}
	defer ReleaseWork(ctx, r, scopeKey, me, "doc-create", title)

	// 15-minute same-title gate (authoritative table check inside the
	// claim window — catches sequential duplicates the claim can't).
	holdScope := "doc-create:" + norm
	forceArmed := force
	if forceArmed {
		_, armed := r.ConsumeHold(ctx, me, holdScope)
		forceArmed = armed
	}
	if !forceArmed {
		var dupID, dupTitle, dupBy string
		var dupAt time.Time
		err := s.Pool.QueryRow(ctx, `
			SELECT id, title, created_by, created_at FROM documents
			 WHERE company_id = $1 AND created_by <> $2
			   AND created_at > NOW() - INTERVAL '15 minutes'
			 ORDER BY created_at DESC LIMIT 1`, companyID, me).Scan(&dupID, &dupTitle, &dupBy, &dupAt)
		if err == nil && NormalizeWorkSubject(dupTitle) == norm {
			r.RecordHold(ctx, me, holdScope, 0)
			ageSec := int64(time.Since(dupAt).Seconds())
			if ageSec < 1 {
				ageSec = 1
			}
			return &DocCreateResult{Held: true, Reason: fmt.Sprintf(
				"HELD — document NOT created. %s already created %q (%s) %ds ago — this work is DONE; a second copy is duplicate clutter. If you GENUINELY need a separate doc with this same title, rerun with --force.", dupBy, dupTitle, dupID, ageSec)}, nil
		}
	}

	docID := "doc_" + shortID()
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO documents (id, company_id, title, created_by) VALUES ($1, $2, $3, $4)`,
		docID, companyID, title[:min200(title)], me); err != nil {
		return nil, err
	}
	// Body seeding: parse the Markdown-ish body into blocks and insert
	// each as a paragraph in the room's default fragment (rooms.ts
	// docCreate parity — the doc is born WITH its content, so a followup
	// `cumora doc read` shows the seed text immediately).
	if strings.TrimSpace(body) != "" {
		if m := rooms; m != nil {
			var ops []document.AgentEditOp
			for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
				if strings.TrimSpace(line) != "" {
					ops = append(ops, document.AgentEditOp{Kind: "append", Text: strings.TrimSpace(line)})
				}
			}
			if len(ops) > 0 {
				if _, err := m.ApplyAgentEdit(ctx, docID, me, ops); err != nil {
					return nil, err
				}
			}
		}
	}
	// publish CH_DOCS document.created (bus already lives on Redis).
	payload, _ := json.Marshal(map[string]any{
		"type": "doc.changed", "kind": "document.created",
		"companyId": companyID, "documentId": docID, "actorId": me,
	})
	_ = r.Publish(ctx, "cumora:docs", string(payload))

	return &DocCreateResult{DocID: docID, Title: title}, nil
}

func min200(s string) int {
	if len(s) > 200 {
		return 200
	}
	return len(s)
}

// duplicateWorkMessage mirrors cli.ts duplicateWorkErrorMessage.
func duplicateWorkMessage(existing *WorklogEntry) string {
	if existing == nil {
		return "another agent is already working on this — don't duplicate."
	}
	ageSec := (time.Now().UnixMilli() - existing.StartedAt) / 1000
	if ageSec < 1 {
		ageSec = 1
	}
	return fmt.Sprintf(
		"%s started %s on %q %ds ago — don't duplicate. Wait for them to finish (claims auto-expire after 5 min if they stall), or react on the relevant message and step back. If your angle is genuinely different from theirs, rephrase your subject distinctly enough that the system sees it as a separate request.",
		existing.AgentID, existing.TaskType, existing.Subject, ageSec)
}

// Doc renders the ls output (text or JSON).
func Doc(ctx context.Context, s *Store, companyID string, asJSON bool) (string, error) {
	rows, err := s.DocList(ctx, companyID)
	if err != nil {
		return "", err
	}
	if asJSON {
		out, err := json.MarshalIndent(rows, "", "  ")
		if err != nil {
			return "", err
		}
		return string(out), nil
	}
	if len(rows) == 0 {
		return "(no documents in this workspace)", nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d document(s):\n\n", len(rows))
	for _, d := range rows {
		id := d.ID
		if len(id) > 24 {
			id = id[:24]
		}
		if len(id) < 24 {
			id += strings.Repeat(" ", 24-len(id))
		}
		fmt.Fprintf(&b, "  %s %s\n", id, d.Title)
	}
	return b.String(), nil
}
