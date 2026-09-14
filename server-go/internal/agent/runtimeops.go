// Runtime-facing store operations (parity with the /runtime HTTP
// surface in server/src/agents/runtime/server.ts). These are the DB
// side of what the agent-runner pods / BYOA daemons call: persona,
// context, events, runs lifecycle, status, notices.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// PersonaRow mirrors the Node getPersona row surface the daemon needs.
type PersonaRow struct {
	ID        string  `json:"id"`
	CompanyID string  `json:"companyId"`
	Name      string  `json:"name"`
	Role      *string `json:"role"`
	Style     string  `json:"style"`
	Model     *string `json:"model"`
	Status    string  `json:"status"`
}

func (s *Store) LoadPersona(ctx context.Context, agentID string) (*PersonaRow, error) {
	var p PersonaRow
	err := s.Pool.QueryRow(ctx, `
		SELECT id, company_id, name, role, COALESCE(system_prompt,''), model, status
		  FROM participants WHERE id = $1 AND kind = 'agent' AND departed_at IS NULL`,
		agentID).Scan(&p.ID, &p.CompanyID, &p.Name, &p.Role, &p.Style, &p.Model, &p.Status)
	if err != nil {
		if err.Error() == "no rows in result set" {
			return nil, nil
		}
		return nil, err
	}
	return &p, nil
}

// ConversationCompanyID resolves the owning company of a conversation
// (conversation/company-id endpoint).
func (s *Store) ConversationCompanyID(ctx context.Context, convoID string) (string, error) {
	var companyID string
	err := s.Pool.QueryRow(ctx,
		`SELECT company_id FROM conversations WHERE id = $1`, convoID).Scan(&companyID)
	if err != nil {
		return "", err
	}
	return companyID, nil
}

// IsConversationMember reports whether agentID is a member of convoID,
// optionally scoped to companyID (JWT-pinned write guard).
func (s *Store) IsConversationMember(ctx context.Context, convoID, agentID, companyID string) (bool, error) {
	var one int
	err := s.Pool.QueryRow(ctx, `
		SELECT 1 FROM conversations
		 WHERE id = $1
		   AND ($3::text IS NULL OR company_id = $3)
		   AND members @> to_jsonb(ARRAY[$2::text])
		 LIMIT 1`,
		convoID, agentID, nullable(companyID)).Scan(&one)
	if err != nil {
		if err.Error() == "no rows in result set" {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// ContextRow is one conversation's recent-messages slice (loadContext
// parity — drive from conversation PK + LATERAL most-recent-25).
type ContextRow struct {
	ConversationID string       `json:"conversation_id"`
	Messages       []MessageRow `json:"messages"`
}

// LoadAgentContext returns the most recent messages (up to 25) for
// each given conversation (the loadContext shape the daemon feeds the
// big brain).
func (s *Store) LoadAgentContext(ctx context.Context, convoIDs []string) ([]ContextRow, error) {
	if len(convoIDs) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(convoIDs))
	seen := map[string]bool{}
	for _, id := range convoIDs {
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	out := make([]ContextRow, 0, len(ids))
	for _, cid := range ids {
		rows, err := s.Pool.Query(ctx, `
			SELECT id, sequence, author_id, body, kind FROM messages
			 WHERE conversation_id = $1 AND kind = 'text'
			 ORDER BY sequence DESC LIMIT 25`, cid)
		if err != nil {
			return nil, err
		}
		msgs := make([]MessageRow, 0, 25)
		for rows.Next() {
			var m MessageRow
			if err := rows.Scan(&m.ID, &m.Sequence, &m.AuthorID, &m.Body, &m.Kind); err != nil {
				rows.Close()
				return nil, err
			}
			msgs = append(msgs, m)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		// Reverse to ascending sequence (the Node LATERAL returns DESC;
		// the renderer expects oldest-first).
		for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
			msgs[i], msgs[j] = msgs[j], msgs[i]
		}
		out = append(out, ContextRow{ConversationID: cid, Messages: msgs})
	}
	return out, nil
}

// RecordAgentEvent inserts one agent_events row (recordEvent parity).
func (s *Store) RecordAgentEvent(ctx context.Context, runID, agentID, companyID, kind, level, title string, data map[string]any, stage string) error {
	if level == "" {
		level = "info"
	}
	raw, _ := json.Marshal(data)
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO agent_events (id, run_id, company_id, agent_id, kind, level, title, data)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8::jsonb)`,
		newID("ev"), runID, nullable(companyID), agentID, kind, level, title, raw)
	if err != nil {
		return fmt.Errorf("record agent event: %w", err)
	}
	return nil
}

// TouchAgentRun refreshes the run's updated_at so the stale-run
// sweeper doesn't reap a long engine turn (runs/:runId/heartbeat).
func (s *Store) TouchAgentRun(ctx context.Context, runID string) error {
	_, err := s.Pool.Exec(ctx,
		`UPDATE agent_runs SET updated_at = NOW() WHERE id = $1`, runID)
	return err
}

// FinishAgentRun writes the terminal run state (runs/:runId/finish).
func (s *Store) FinishAgentRun(ctx context.Context, runID, status, summary, errorMsg string, toolCallCount, tokenCount int, model string) error {
	_, err := s.Pool.Exec(ctx, `
		UPDATE agent_runs
		   SET status = $2, stage = 'idle', summary = $3, error = $4,
		       tool_call_count = $5, token_count = $6, model = $7,
		       finished_at = NOW(), updated_at = NOW()
		 WHERE id = $1`,
		runID, status, nullable(summary), nullable(errorMsg), toolCallCount, tokenCount, nullable(model))
	if err != nil {
		return fmt.Errorf("finish run: %w", err)
	}
	return nil
}

// SetParticipantStatus flips a participant's status column and
// publishes CH_STATUS (status + status/heartbeat endpoints).
func (s *Store) SetParticipantStatus(ctx context.Context, r RedisAccess, agentID, status string) error {
	var companyID string
	err := s.Pool.QueryRow(ctx, `
		UPDATE participants SET status = $2, status_updated_at = NOW()
		 WHERE id = $1 RETURNING company_id`, agentID, status).Scan(&companyID)
	if err != nil {
		return err
	}
	if r != nil {
		payload, _ := json.Marshal(map[string]any{
			"type": "participants.status", "participantId": agentID,
			"status": status, "companyId": companyID,
		})
		_ = r.Publish(ctx, "cgpool:status", string(payload))
	}
	return nil
}

// MarkConversationRead upserts the per-agent read cursor for the
// conversation (steering-dedup; conversation/mark-read).
func (s *Store) MarkConversationRead(ctx context.Context, agentID, convoID, upToMessageID string) error {
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO conversation_reads (user_id, conversation_id, last_read_message_id, last_read_at)
		VALUES ($1,$2,$3,NOW())
		ON CONFLICT (user_id, conversation_id)
		DO UPDATE SET last_read_message_id = $3, last_read_at = NOW()`,
		agentID, convoID, upToMessageID)
	if err != nil {
		return fmt.Errorf("mark conversation read: %w", err)
	}
	return nil
}

// PostSystemNotice inserts a system-kind message and publishes
// CH_MESSAGE_NEW; returns posted=false when the dedupe key is held by
// another caller (notices endpoint).
func (s *Store) PostSystemNotice(ctx context.Context, r RedisAccess, convoID, companyID, agentID, noticeKind, text, dedupeKey string, dedupeTTL time.Duration) (bool, error) {
	if dedupeTTL <= 0 {
		dedupeTTL = time.Hour
	}
	if r != nil {
		acquired := r.Claim(ctx, "notice:"+dedupeKey, dedupeTTL)
		if !acquired {
			return false, nil
		}
	}
	body := mustNoticeBody(noticeKind, text)

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var seq int64
	if err := tx.QueryRow(ctx, `
		INSERT INTO conversation_counters (conversation_id, next_sequence)
		VALUES ($1, 2)
		ON CONFLICT (conversation_id)
		DO UPDATE SET next_sequence = conversation_counters.next_sequence + 1
		RETURNING next_sequence - 1`, convoID).Scan(&seq); err != nil {
		return false, err
	}
	messageID := newID("m")
	if _, err := tx.Exec(ctx, `
		INSERT INTO messages (id, conversation_id, author_id, kind, body, sequence, company_id)
		VALUES ($1,$2,$3,'system',$4,$5,$6)`,
		messageID, convoID, agentID, body, seq, nullable(companyID)); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}

	// Broadcast CH_MESSAGE_NEW so every connected client + scheduler
	// sees the notice like any other message.
	if r != nil {
		payload, _ := json.Marshal(map[string]any{
			"type": "message.new", "conversationId": convoID, "companyId": companyID,
			"message": map[string]any{
				"id": messageID, "authorId": agentID, "kind": "system", "body": body,
				"sequence": seq, "at": time.Now().UTC().Format(time.RFC3339),
			},
		})
		_ = r.Publish(ctx, "cgpool:msg.new", string(payload))
	}
	return true, nil
}

func mustNoticeBody(noticeKind, text string) string {
	b, _ := json.Marshal(map[string]string{"kind": "notice", "noticeKind": noticeKind, "text": text})
	return string(b)
}

// ClimateRow is one agent_climate row.
type ClimateRow struct {
	AboutID   string  `json:"about_id"`
	Affinity  float64 `json:"affinity"`
	Trust     float64 `json:"trust"`
	LastNote  string  `json:"last_note"`
	UpdatedAt any     `json:"updated_at"`
}

// ClimateList returns the agent's top-24 most-recently-updated climate
// rows (loadClimate parity).
func (s *Store) ClimateList(ctx context.Context, agentID string) ([]ClimateRow, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT about_id, affinity, trust, last_note, updated_at
		  FROM agent_climate
		 WHERE agent_id = $1
		 ORDER BY updated_at DESC LIMIT 24`, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ClimateRow{}
	for rows.Next() {
		var r ClimateRow
		if err := rows.Scan(&r.AboutID, &r.Affinity, &r.Trust, &r.LastNote, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// FaceRow is one participant portrait.
type FaceRow struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Role      *string `json:"role"`
	AvatarURL *string `json:"avatar_url"`
}

// Faces returns avatar portraits for the given participant ids
// (loadFaces parity).
func (s *Store) Faces(ctx context.Context, participantIDs []string) ([]FaceRow, error) {
	if len(participantIDs) == 0 {
		return nil, nil
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT id, name, role, avatar_url FROM participants
		 WHERE id = ANY($1::text[])`, participantIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FaceRow{}
	for rows.Next() {
		var r FaceRow
		if err := rows.Scan(&r.ID, &r.Name, &r.Role, &r.AvatarURL); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RecordTriage inserts one agent_triages row (BYOA local triage cost
// ledger; recordTriage parity).
func (s *Store) RecordTriage(ctx context.Context, agentID, companyID, source, model string, actionable bool, reason string) error {
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO agent_triages (id, agent_id, company_id, source, model, actionable, reason)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		newID("tg"), agentID, nullable(companyID), source, nullable(model), actionable, nullable(reason))
	if err != nil {
		return fmt.Errorf("record triage: %w", err)
	}
	return nil
}

// --- workspace (agent virtual FS) ----------------------------------------

// WorkspaceRow is one agent_workspace entry.
type WorkspaceRow struct {
	Path      string    `json:"path"`
	Body      string    `json:"body"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// WorkspaceList returns the agent's workspace entries, optional path
// prefix filter, path-ascending.
func (s *Store) WorkspaceList(ctx context.Context, agentID, prefix string) ([]WorkspaceRow, error) {
	where := `agent_id = $1`
	args := []any{agentID}
	if prefix != "" {
		args = append(args, prefix+"%")
		where += ` AND path LIKE $` + fmt.Sprint(len(args))
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT path, body, updated_at FROM agent_workspace WHERE `+where+` ORDER BY path ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WorkspaceRow{}
	for rows.Next() {
		var r WorkspaceRow
		if err := rows.Scan(&r.Path, &r.Body, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// WorkspaceRead returns one workspace file (err when missing).
func (s *Store) WorkspaceRead(ctx context.Context, agentID, path string) (string, error) {
	var body string
	err := s.Pool.QueryRow(ctx,
		`SELECT body FROM agent_workspace WHERE agent_id=$1 AND path=$2`, agentID, path).Scan(&body)
	if err != nil {
		return "", err
	}
	return body, nil
}

// WorkspaceWrite upserts a workspace file (memory/ docs carry meta for
// the memory list view; everything else is plain).
func (s *Store) WorkspaceWrite(ctx context.Context, agentID, path, body, companyID string) error {
	meta := "{}"
	if strings.HasPrefix(path, "memory/") {
		kind := NormalizeMemoryKind(strings.TrimSuffix(strings.TrimPrefix(path, "memory/"), "/"+strings.TrimPrefix(path, "memory/")))
		if i := strings.Index(path[7:], "/"); i >= 0 {
			kind = NormalizeMemoryKind(path[7 : 7+i])
		}
		about := "general"
		meta = fmt.Sprintf(`{"kind":%q,"about":%q}`, kind, about)
	}
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO agent_workspace (agent_id, path, body, meta, company_id, updated_at)
		VALUES ($1,$2,$3,$4::jsonb,$5,NOW())
		ON CONFLICT (agent_id, path)
		DO UPDATE SET body=$3, meta=$4::jsonb, company_id=$5, updated_at=NOW()`,
		agentID, path, body, meta, nullable(companyID))
	if err != nil {
		return fmt.Errorf("workspace write: %w", err)
	}
	return nil
}

// WorkspaceDelete removes a workspace file (used by `cgpool workspace rm`).
func (s *Store) WorkspaceDelete(ctx context.Context, agentID, path string) error {
	_, err := s.Pool.Exec(ctx,
		`DELETE FROM agent_workspace WHERE agent_id = $1 AND path = $2`,
		agentID, path)
	return err
}

// WorkspaceListDir returns the immediate children of a directory path,
// marking each as dir (true) or file (false). The dir prefix is the
// agent's path (no leading slash); root is "".
func (s *Store) WorkspaceListDir(ctx context.Context, agentID, dir string) ([]FuseEntry, error) {
	prefix := dir
	if prefix != "" {
		prefix += "/"
	}
	like := escapeLike(prefix) + "%"
	rows, err := s.Pool.Query(ctx,
		`SELECT path FROM agent_workspace
		 WHERE agent_id = $1 AND path LIKE $2 ESCAPE '\'`,
		agentID, like)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		rel := p[len(prefix):]
		if rel == "" {
			continue
		}
		if i := strings.Index(rel, "/"); i >= 0 {
			seen[rel[:i]] = true
		} else {
			seen[rel] = false
		}
	}
	out := make([]FuseEntry, 0, len(seen))
	for name, isDir := range seen {
		out = append(out, FuseEntry{Name: name, IsDir: isDir})
	}
	return out, rows.Err()
}

// FuseEntry is one row in a /fs/list response.
type FuseEntry struct {
	Name  string `json:"name"`
	IsDir bool   `json:"isDir"`
}

// FuseStat is the /fs/stat response shape.
type FuseStat struct {
	Exists bool `json:"exists"`
	IsDir  bool `json:"isDir"`
	Size   int  `json:"size"`
}

// WorkspaceStat returns existence / kind / size for a path. Root ""
// always exists as a directory.
func (s *Store) WorkspaceStat(ctx context.Context, agentID, path string) (FuseStat, error) {
	if path == "" {
		return FuseStat{Exists: true, IsDir: true}, nil
	}
	var size int
	err := s.Pool.QueryRow(ctx,
		`SELECT LENGTH(body) FROM agent_workspace WHERE agent_id=$1 AND path=$2`,
		agentID, path).Scan(&size)
	if err == nil {
		return FuseStat{Exists: true, Size: size}, nil
	}
	// Try implicit directory (any row under this prefix).
	like := escapeLike(path) + "/%"
	var n int
	if err := s.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM agent_workspace
		 WHERE agent_id = $1 AND path LIKE $2 ESCAPE '\' LIMIT 1`,
		agentID, like).Scan(&n); err != nil {
		return FuseStat{}, err
	}
	if n > 0 {
		return FuseStat{Exists: true, IsDir: true}, nil
	}
	return FuseStat{}, nil
}

// escapeLike escapes SQL LIKE wildcards so user-supplied path
// characters (% and _) become literals.
func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}
