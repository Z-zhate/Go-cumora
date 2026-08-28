// cumora memory — the agent's persistent notes (cli.ts cmdMemory
// parity): list with about/kind filters, note write (with agent_log
// entry), pin toggle. Memory rows live in agent_workspace under
// memory/<kind>/<id>.md; structured fields in the meta JSONB.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// memoryKinds mirrors MEMORY_KINDS; unknown kinds normalize to
// "observation".
var memoryKinds = map[string]bool{
	"observation": true, "preference": true, "fact": true, "decision": true, "note": true,
}

// NormalizeMemoryKind maps an arbitrary string onto the allowed set.
func NormalizeMemoryKind(raw string) string {
	s := strings.TrimSpace(strings.ToLower(raw))
	if memoryKinds[s] {
		return s
	}
	return "observation"
}

// MemoryRow is one listed memory (parsed from the workspace path).
type MemoryRow struct {
	ID        string         `json:"id"`
	Kind      string         `json:"kind"`
	About     *string        `json:"about"`
	Body      string         `json:"body"`
	Pinned    bool           `json:"pinned"`
	CreatedAt time.Time      `json:"created_at"`
	Meta      map[string]any `json:"-"`
}

// MemoryList returns the agent's memories, optionally filtered by about
// and kind, newest-first (pinned first), capped at limit (max 100).
func (s *Store) MemoryList(ctx context.Context, agentID, about, kind string, limit int) ([]MemoryRow, error) {
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	where := `agent_id = $1 AND path LIKE 'memory/%'`
	params := []any{agentID}
	if about != "" {
		params = append(params, about)
		where += fmt.Sprintf(` AND meta->>'about' = $%d`, len(params))
	}
	if kind != "" {
		params = append(params, "memory/"+NormalizeMemoryKind(kind)+"/%")
		where += fmt.Sprintf(` AND path LIKE $%d`, len(params))
	}
	params = append(params, limit)

	rows, err := s.Pool.Query(ctx, fmt.Sprintf(`
		SELECT path, body, meta, updated_at
		  FROM agent_workspace WHERE %s
		  ORDER BY COALESCE((meta->>'pinned')::boolean, false) DESC, updated_at DESC
		  LIMIT $%d`, where, len(params)), params...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MemoryRow
	for rows.Next() {
		var path, body string
		var metaRaw json.RawMessage
		var updated time.Time
		if err := rows.Scan(&path, &body, &metaRaw, &updated); err != nil {
			return nil, err
		}
		segs := strings.Split(path, "/")
		kind := "note"
		if len(segs) > 1 {
			kind = segs[1]
		}
		id := ""
		if len(segs) > 2 {
			id = strings.TrimSuffix(segs[2], ".md")
		}
		var meta map[string]any
		_ = json.Unmarshal(metaRaw, &meta)
		var about *string
		if a, ok := meta["about"].(string); ok && a != "" {
			about = &a
		}
		pinned, _ := meta["pinned"].(bool)
		out = append(out, MemoryRow{
			ID: id, Kind: kind, About: about, Body: body, Pinned: pinned,
			CreatedAt: updated, Meta: meta,
		})
	}
	return out, rows.Err()
}

// MemoryNote writes a new memory (memory/<kind>/<id>.md) plus the
// agent_log entry. When an Embedder is wired and pgvector is present,
// the body is embedded BEFORE the insert so the row lands with both
// (cli.ts cmdMemory note parity); otherwise the vector stays NULL and
// the background backfill fills it in later.
func (s *Store) MemoryNote(ctx context.Context, e Embedder, agentID, companyID, body, about, rawKind, id string) (string, error) {
	kind := NormalizeMemoryKind(rawKind)
	if id == "" {
		id = "mem-" + shortID()
	}
	path := fmt.Sprintf("memory/%s/%s.md", kind, id)
	meta := map[string]any{
		"type": "memory", "kind": kind, "about": nilIfEmpty(about),
		"pinned": false, "source": nil, "createdAt": time.Now().UTC().Format(time.RFC3339),
	}
	metaJSON, _ := json.Marshal(meta)
	embedding, hasEmbedding := s.EmbedMemoryAtWrite(ctx, e, body)

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if hasEmbedding {
		if _, err := tx.Exec(ctx, `
			INSERT INTO agent_workspace (agent_id, path, body, meta, embedding, company_id, updated_at)
			VALUES ($1, $2, $3, $4::jsonb, $5::vector, $6, NOW())`,
			agentID, path, body, metaJSON, embedding, companyID); err != nil {
			return "", err
		}
	} else if _, err := tx.Exec(ctx, `
		INSERT INTO agent_workspace (agent_id, path, body, meta, company_id, updated_at)
		VALUES ($1, $2, $3, $4::jsonb, $5, NOW())`,
		agentID, path, body, metaJSON, companyID); err != nil {
		return "", err
	}
	note := body
	if len(note) > 120 {
		note = note[:120]
	}
	ref, _ := json.Marshal(map[string]any{"memoryId": id, "path": path})
	if _, err := tx.Exec(ctx, `
		INSERT INTO agent_log (id, agent_id, kind, body, ref)
		VALUES ($1, $2, 'note', $3, $4::jsonb)`,
		"log-"+shortID(), agentID, "noted: "+note, ref); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return id, nil
}

// MemoryPin toggles the pinned flag in the meta JSONB; returns the new
// value. Error when the memory id doesn't exist for this agent.
func (s *Store) MemoryPin(ctx context.Context, agentID, id string) (bool, error) {
	var metaRaw json.RawMessage
	err := s.Pool.QueryRow(ctx, `
		UPDATE agent_workspace
		   SET meta = COALESCE(meta, '{}'::jsonb)
		            || jsonb_build_object('pinned', NOT COALESCE((meta->>'pinned')::boolean, false))
		 WHERE agent_id = $1 AND path LIKE $2
		 RETURNING meta`,
		agentID, fmt.Sprintf("memory/%%/%s.md", id)).Scan(&metaRaw)
	if err != nil {
		return false, err
	}
	var meta map[string]any
	_ = json.Unmarshal(metaRaw, &meta)
	pinned, _ := meta["pinned"].(bool)
	return pinned, nil
}

// Memory renders the list output (text or JSON).
func Memory(ctx context.Context, s *Store, me, about, kind string, limit int, asJSON bool) (string, error) {
	rows, err := s.MemoryList(ctx, me, about, kind, limit)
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
		return fmt.Sprintf("(%s has no memory yet)", me), nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d memory record(s) for %s:\n\n", len(rows), me)
	for _, m := range rows {
		pin := "  "
		if m.Pinned {
			pin = "★ "
		}
		about := "-"
		if m.About != nil {
			about = *m.About
		}
		id := m.ID
		if len(id) > 10 {
			id = id[:10]
		}
		body := strings.ReplaceAll(m.Body, "\n", " \\n ")
		if len(body) > 280 {
			body = body[:280]
		}
		fmt.Fprintf(&b, "  %s[%s] %-11s %-10s %s\n      %s\n", pin, id, m.Kind, about, m.CreatedAt.Format("2006-01-02"), body)
	}
	return b.String(), nil
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// shortID returns a 12-hex random id (memory/agent_log ids).
func shortID() string {
	return newID("")[4:] // strip the "m-" style prefix; newID gives <prefix>-<hex>
}
