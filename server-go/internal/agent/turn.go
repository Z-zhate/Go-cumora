// Package agent implements the phase-1 minimal closed loop
// (GO_MIGRATION.md §11 阶段 1): an agent is woken for a conversation,
// the model produces a reply, the reply lands with a correct monotonic
// sequence, and the model call is recorded in llm_calls.
//
// Scope note: this is the runtime skeleton — single conversation turn,
// no scheduler/triage/personas yet. The reply path carries the
// authoritative atomic-dedup gate (conversation_counters UPSERT +
// verbatim recheck) per GO_MIGRATION.md §6.1 gate ③.
package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Model is the minimal model surface the turn needs (the eino
// ResponsesModel satisfies it — see poc/internal/einopoc).
type Model interface {
	// Generate returns the assistant text for the given user prompt.
	Generate(ctx context.Context, prompt string) (string, error)
}

// TurnOptions tunes one Turn call. Zero value = default behavior.
type TurnOptions struct {
	// PromptCharCap is the soft cap on prompt size; turns over it are
	// compressed (75% midpoint, 95% final trim) before the model call.
	PromptCharCap int
	// MaxRetries is the number of retry attempts on transient errors
	// (overloaded / rate_limit / 5xx). 0 = 2.
	MaxRetries int
}

// ClassifyError returns "retry", "failover", or "fatal". Transient
// (overloaded / 429 / 5xx / timeout) → retry; auth/quota/billing →
// failover; everything else → fatal.
func ClassifyError(err error) string {
	if err == nil {
		return "fatal"
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "overloaded"), strings.Contains(msg, "rate_limit"),
		strings.Contains(msg, "rate limit"), strings.Contains(msg, "429"),
		strings.Contains(msg, "timeout"), strings.Contains(msg, "deadline"),
		strings.Contains(msg, "temporarily"), strings.Contains(msg, "503"),
		strings.Contains(msg, "500"), strings.Contains(msg, "502"),
		strings.Contains(msg, "504"):
		return "retry"
	case strings.Contains(msg, "auth"), strings.Contains(msg, "401"),
		strings.Contains(msg, "permission"), strings.Contains(msg, "forbidden"),
		strings.Contains(msg, "quota"), strings.Contains(msg, "billing"),
		strings.Contains(msg, "402"), strings.Contains(msg, "403"):
		return "failover"
	}
	return "fatal"
}

// compressPrompt reduces the inbox transcript to fit within the soft cap.
// At 75% over the cap it drops every other historical message; at 95% it
// keeps only the last N messages. Returns the prompt and the trim stage.
func compressPrompt(prompt string, cap int) (string, string) {
	if cap <= 0 || len(prompt) <= cap {
		return prompt, "none"
	}
	// Mid stage: prompt is 100-150% of cap → drop every other line.
	if len(prompt) <= cap*15/10 {
		lines := strings.Split(prompt, "\n")
		keep := make([]string, 0, len(lines)/2)
		for i, l := range lines {
			if i%2 == 0 || strings.HasPrefix(l, "You are") {
				keep = append(keep, l)
			}
		}
		return strings.Join(keep, "\n"), "75%"
	}
	// Far stage: keep only the system prefix + last 8 transcript lines.
	lines := strings.Split(prompt, "\n")
	if len(lines) <= 10 {
		return prompt, "none"
	}
	head := lines[:1]
	tail := lines[len(lines)-8:]
	return strings.Join(append(head, tail...), "\n"), "95%"
}

// Ledger records one llm_calls row per model invocation.
type Ledger struct {
	Pool *pgxpool.Pool
}

// LlmCall is the wire shape for the llm_calls table.
type LlmCall struct {
	CompanyID string
	AgentID   string
	RunID     string
	ConvoID   string
	Purpose   string
	Source    string
	Model     string
	InTokens  int
	OutTokens int
	// CachedInTokens / CacheCreateTokens / Reasoning are carried so the cloud
	// (pod → /runtime/llm-calls) path records the same cache-aware picture as
	// the Node ledger; dropping them made pod rows un-comparable to Node's.
	CachedInTokens  int
	CacheCreateTokens int
	Reasoning int
	// Measured is false when the caller had no usage block (the row then holds
	// zeros that must not be averaged in as a real measurement).
	Measured  bool
	LatencyMs int
	Status    string
	Error     string
	Extras    map[string]any
}

// Record inserts a ledger row.
func (l *Ledger) Record(ctx context.Context, c LlmCall) error {
	extras, _ := json.Marshal(c.Extras)
	_, err := l.Pool.Exec(ctx, `
		INSERT INTO llm_calls (id, company_id, agent_id, run_id, conversation_id,
			purpose, source, model, input_tokens, cached_input_tokens,
			cache_creation_tokens, output_tokens, reasoning_tokens,
			measured, latency_ms, status, error, extras)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)`,
		newID("llm"), c.CompanyID, c.AgentID, c.RunID, c.ConvoID,
		c.Purpose, c.Source, c.Model, c.InTokens, c.CachedInTokens,
		c.CacheCreateTokens, c.OutTokens, c.Reasoning,
		c.Measured, c.LatencyMs, c.Status, nullable(c.Error), extras)
	if err != nil {
		return fmt.Errorf("ledger insert: %w", err)
	}
	return nil
}

// MessageRow is one message visible to the agent.
type MessageRow struct {
	ID       string
	Sequence int64
	AuthorID string
	Body     string
	Kind     string
}

// Store is the DB access for the loop (RuntimeClient subset).
type Store struct {
	Pool *pgxpool.Pool
	// attach is the object-storage seam for attachment materialization
	// (nil → materializing commands fail with a clear error).
	attach AttachmentUploader
}

// LoadInbox returns the conversation's recent text messages, oldest
// first (the "show me what's going on" surface).
func (s *Store) LoadInbox(ctx context.Context, convoID string, limit int) ([]MessageRow, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id, sequence, author_id, body, kind FROM messages
		 WHERE conversation_id = $1 AND kind = 'text'
		 ORDER BY sequence ASC LIMIT $2`, convoID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MessageRow
	for rows.Next() {
		var r MessageRow
		if err := rows.Scan(&r.ID, &r.Sequence, &r.AuthorID, &r.Body, &r.Kind); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// MemberCount returns the number of members in a conversation (the
// verbatim-dedup gate applies only to 3+ member conversations).
func (s *Store) MemberCount(ctx context.Context, convoID string) (int, error) {
	var members []string
	err := s.Pool.QueryRow(ctx,
		`SELECT members FROM conversations WHERE id = $1`, convoID).Scan(&members)
	if err != nil {
		return 0, err
	}
	return len(members), nil
}

// SendMessage claims the next sequence and inserts the message
// atomically (conversation_counters UPSERT row lock held to COMMIT =
// the serialization point). Implements gate ③: inside the lock, the
// last peer text message is re-checked verbatim; on a match the
// transaction rolls back and returns ErrVerbatimDuplicate.
func (s *Store) SendMessage(ctx context.Context, convoID, authorID, body string) (int64, error) {
	return s.SendMessageWithAttachment(ctx, convoID, authorID, body, nil)
}

// SendMessageWithAttachment is SendMessage plus an optional attachment
// JSONB payload (cli.ts reply --attach/--attach-text/--attach-bytes
// parity).
func (s *Store) SendMessageWithAttachment(ctx context.Context, convoID, authorID, body string, attachment map[string]any) (int64, error) {
	return s.SendMessageWithQuote(ctx, convoID, authorID, body, "", attachment, false, false)
}

// SendMessageWithQuote is the full insert: sequence claim, optional
// quote target validation (same conversation only), verbatim gate, then
// the message row.
func (s *Store) SendMessageWithQuote(ctx context.Context, convoID, authorID, body, quotedMessageID string, attachment map[string]any, enforceMonologue, enforceSelfVerbatim bool) (int64, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)

	var seq int64
	err = tx.QueryRow(ctx, `
		INSERT INTO conversation_counters (conversation_id, next_sequence)
		VALUES ($1, 2)
		ON CONFLICT (conversation_id)
		DO UPDATE SET next_sequence = conversation_counters.next_sequence + 1
		RETURNING next_sequence - 1`, convoID).Scan(&seq)
	if err != nil {
		return 0, fmt.Errorf("claim sequence: %w", err)
	}

	// Gate ③: verbatim re-check inside the lock (3+ member convos only,
	// mirroring cli.ts's members.length > 2 guard).
	n, err := s.MemberCount(ctx, convoID)
	if err != nil {
		return 0, err
	}
	if n > 2 && strings.TrimSpace(body) != "" {
		var peerSeq int64
		var peerBody string
		err := tx.QueryRow(ctx, `
			SELECT sequence, body FROM messages
			 WHERE conversation_id = $1 AND author_id <> $2 AND kind = 'text'
			 ORDER BY sequence DESC LIMIT 1`, convoID, authorID).Scan(&peerSeq, &peerBody)
		if err == nil && strings.TrimSpace(peerBody) == strings.TrimSpace(body) {
			return 0, ErrVerbatimDuplicate{PeerSeq: peerSeq}
		}
	}

	// Gate ③b: authoritative anti-monologue re-check (agents only, opt-in
	// via enforceMonologue — the pre-insert check in ReplyWithAttachment
	// is check-then-act and two parallel replies — e.g. a duplicated
	// agent tool call — both read the pre-race tail and both insert, one
	// body posted twice. The sequence claim above holds the conversation
	// counter row lock until commit, so this check serializes against
	// any sibling in flight).
	if enforceMonologue && n > 2 {
		var lastAuthor string
		var lastAt time.Time
		err := tx.QueryRow(ctx, `
			SELECT author_id, created_at FROM messages
			 WHERE conversation_id = $1
			 ORDER BY sequence DESC LIMIT 1`, convoID).Scan(&lastAuthor, &lastAt)
		if err == nil && lastAuthor == authorID {
			if age := time.Since(lastAt); age < MonologueWindow {
				ageSec := int64(age.Seconds())
				if ageSec < 1 {
					ageSec = 1
				}
				return 0, ErrMonologueDuplicate{AgeSec: ageSec}
			}
		} else if err != nil && err.Error() != "no rows in result set" {
			return 0, err
		}
	}


	// Gate ③c: self-verbatim duplicate check. NOT bypassable by
	// --continue (that's the point — duplicated agent tool calls carry
	// --continue precisely because they saw a HELD prompt, and identical
	// consecutive self-text is a repost bug, not an override). The
	// sequence claim's row lock serializes racing siblings, so each one
	// sees the previous sibling's committed insert.
	if enforceSelfVerbatim && strings.TrimSpace(body) != "" {
		var lastAuthor, lastBody string
		err := tx.QueryRow(ctx, `
			SELECT author_id, body FROM messages
			 WHERE conversation_id = $1
			 ORDER BY sequence DESC LIMIT 1`, convoID).Scan(&lastAuthor, &lastBody)
		if err == nil && lastAuthor == authorID && strings.TrimSpace(lastBody) == strings.TrimSpace(body) {
			return 0, ErrSelfDuplicate{}
		} else if err != nil && err.Error() != "no rows in result set" {
			return 0, err
		}
	}
	var attJSON any
	if attachment != nil {
		attJSON, _ = json.Marshal(attachment)
	}
	var quoted any
	if quotedMessageID != "" {
		// Cross-conversation quote would leak content; reject here.
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM messages WHERE id = $1 AND conversation_id = $2)`,
			quotedMessageID, convoID).Scan(&ok); err != nil || !ok {
			return 0, fmt.Errorf("quote target %q not in conversation %s", quotedMessageID, convoID)
		}
		quoted = quotedMessageID
	}
	var companyID *string
	if err := tx.QueryRow(ctx, `SELECT company_id FROM conversations WHERE id = $1`, convoID).Scan(&companyID); err != nil {
		return 0, fmt.Errorf("lookup company: %w", err)
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO messages (id, conversation_id, author_id, kind, body, sequence, company_id, attachment, quoted_message_id)
		VALUES ($1,$2,$3,'text',$4,$5,$6,$7::jsonb,$8)`,
		newID("m"), convoID, authorID, body, seq, companyID, attJSON, quoted)
	if err != nil {
		return 0, fmt.Errorf("insert message: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return seq, nil
}

// SendMessageWithQuoteID returns the durable message id together with
// its sequence. The legacy SendMessageWithQuote API remains unchanged;
// HTTP callers use this to keep DB/bus/push/response ids identical.
func (s *Store) SendMessageWithQuoteID(ctx context.Context, convoID, authorID, body, quotedMessageID string, attachment map[string]any) (string, int64, error) {
	seq, err := s.SendMessageWithQuote(ctx, convoID, authorID, body, quotedMessageID, attachment, false, false)
	if err != nil {
		return "", 0, err
	}
	var id string
	if err := s.Pool.QueryRow(ctx, `SELECT id FROM messages WHERE conversation_id=$1 AND author_id=$2 AND sequence=$3 LIMIT 1`, convoID, authorID, seq).Scan(&id); err != nil {
		return "", 0, err
	}
	return id, seq, nil
}

// QuotedSummary returns the reply-quote snapshot for `quotedID` in the same
// shape the messages-list query emits (messages.go AS quoted): id, authorId,
// kind, body (first 240 chars), sequence. Nil when the quoted message is
// missing (deleted or cross-conversation) — callers pass null through so the
// renderer keeps its "[message deleted]" placeholder semantics.
func (s *Store) QuotedSummary(ctx context.Context, convoID, quotedID string) (json.RawMessage, error) {
	if quotedID == "" {
		return nil, nil
	}
	var raw json.RawMessage
	err := s.Pool.QueryRow(ctx, `
		SELECT jsonb_build_object('id', qm.id, 'authorId', qm.author_id, 'kind', qm.kind, 'body', LEFT(qm.body,240), 'sequence', qm.sequence)
		  FROM messages qm WHERE qm.id=$1 AND qm.conversation_id=$2`, quotedID, convoID).Scan(&raw)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

// PeerMessagesAfter returns peer text messages with seq > baseline,
// ascending — gate ①'s "what haven't I been shown" query.
func (s *Store) PeerMessagesAfter(ctx context.Context, convoID, me string, baseline int64, limit int) ([]MessageRow, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT sequence, author_id, body, kind FROM messages
		 WHERE conversation_id = $1 AND author_id <> $2 AND kind = 'text'
		   AND sequence > $3
		 ORDER BY sequence ASC LIMIT $4`, convoID, me, baseline, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MessageRow
	for rows.Next() {
		var r MessageRow
		if err := rows.Scan(&r.Sequence, &r.AuthorID, &r.Body, &r.Kind); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// LastPeerText returns the most recent peer text message (nil when the
// peer has never posted text) — gates ② and ③.
func (s *Store) LastPeerText(ctx context.Context, convoID, me string) (*MessageRow, error) {
	var r MessageRow
	err := s.Pool.QueryRow(ctx, `
		SELECT sequence, author_id, body, kind FROM messages
		 WHERE conversation_id = $1 AND author_id <> $2 AND kind = 'text'
		 ORDER BY sequence DESC LIMIT 1`, convoID, me).Scan(&r.Sequence, &r.AuthorID, &r.Body, &r.Kind)
	if err != nil {
		if err.Error() == "no rows in result set" {
			return nil, nil
		}
		return nil, err
	}
	return &r, nil
}

// ConversationKind returns the conversation's kind.
func (s *Store) ConversationKind(ctx context.Context, convoID string) (string, error) {
	var kind string
	err := s.Pool.QueryRow(ctx, `SELECT kind FROM conversations WHERE id = $1`, convoID).Scan(&kind)
	return kind, err
}

// ConversationWakeInfo is what the scheduler needs to route a wake:
// members, conversation kind, and currently-muted agent ids.
type ConversationWakeInfo struct {
	Members       []string
	Kind          string
	MutedAgentIDs []string
}

// LoadConversationWakeInfo returns the routing surface for a message.new
// wake (parity with scheduler.ts wake()'s conversation query).
func (s *Store) LoadConversationWakeInfo(ctx context.Context, convoID string) (*ConversationWakeInfo, error) {
	var info ConversationWakeInfo
	err := s.Pool.QueryRow(ctx, `
		SELECT c.members, c.kind,
		       COALESCE(array_agg(mu.user_id) FILTER (WHERE mu.user_id IS NOT NULL), ARRAY[]::text[]) AS muted_agent_ids
		  FROM conversations c
		  LEFT JOIN conversation_mutes mu ON mu.conversation_id = c.id
		   AND (mu.muted_until IS NULL OR mu.muted_until > NOW())
		 WHERE c.id = $1
		 GROUP BY c.id`, convoID).Scan(&info.Members, &info.Kind, &info.MutedAgentIDs)
	if err != nil {
		return nil, err
	}
	return &info, nil
}

// IsAgent reports whether the participant id is an agent.
func (s *Store) IsAgent(ctx context.Context, id string) (bool, error) {
	var kind string
	err := s.Pool.QueryRow(ctx,
		`SELECT kind FROM participants WHERE id = $1 LIMIT 1`, id).Scan(&kind)
	if err != nil {
		if err.Error() == "no rows in result set" {
			return false, nil
		}
		return false, err
	}
	return kind == "agent", nil
}

// IsActiveAgent reports whether the participant id is an agent that is still
// on the roster (not off-boarded). Wake routing must use this: a departed
// agent left in conversations.members would otherwise still be woken and
// still reply.
func (s *Store) IsActiveAgent(ctx context.Context, id string) (bool, error) {
	var one int
	err := s.Pool.QueryRow(ctx,
		`SELECT 1 FROM participants
		  WHERE id = $1 AND kind = 'agent' AND departed_at IS NULL LIMIT 1`, id).Scan(&one)
	if err != nil {
		if err.Error() == "no rows in result set" {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// MessageAuthor returns the author of a message (best-effort for quoted
// resolution in muted-wake policy).
func (s *Store) MessageAuthor(ctx context.Context, messageID string) (string, error) {
	var author string
	err := s.Pool.QueryRow(ctx,
		`SELECT author_id FROM messages WHERE id = $1`, messageID).Scan(&author)
	if err != nil {
		return "", err
	}
	return author, nil
}

func (s *Store) ParticipantName(ctx context.Context, participantID string) string {
	var name string
	if err := s.Pool.QueryRow(ctx, `SELECT COALESCE(name,$1) FROM participants WHERE id=$1 LIMIT 1`, participantID).Scan(&name); err != nil || name == "" {
		return participantID
	}
	return name
}

// LastMessage returns the most recent message in the conversation
// (monologue gate), nil when the conversation has no messages.
func (s *Store) LastMessage(ctx context.Context, convoID string) (*LastMessageRow, error) {
	var r LastMessageRow
	err := s.Pool.QueryRow(ctx, `
		SELECT author_id, created_at FROM messages
		 WHERE conversation_id = $1
		 ORDER BY sequence DESC LIMIT 1`, convoID).Scan(&r.AuthorID, &r.CreatedAt)
	if err != nil {
		if err.Error() == "no rows in result set" {
			return nil, nil
		}
		return nil, err
	}
	return &r, nil
}

// LastMessageRow is the monologue-gate probe result.
type LastMessageRow struct {
	AuthorID  string
	CreatedAt time.Time
}


// ErrSelfDuplicate is the non-bypassable self-verbatim rejection
// (gate ③c): the immediately-prior message in the conversation is our
// own with identical text — a duplicated reply tool call, not an
// intentional override.
type ErrSelfDuplicate struct{}

func (e ErrSelfDuplicate) Error() string {
	return "duplicate of your own immediately-prior message (identical text already posted) — a repeated tool call, not a new message; don't repost"
}
// ErrVerbatimDuplicate mirrors the HELD-on-verbatim outcome (gate ③).
type ErrVerbatimDuplicate struct {
	PeerSeq int64
}

func (e ErrVerbatimDuplicate) Error() string {
	return fmt.Sprintf("HELD — verbatim duplicate of the immediately-prior peer post (seq=%d)", e.PeerSeq)
}

// ErrMonologueDuplicate mirrors the anti-monologue rejection (gate ③b):
// a racing parallel reply tried to post a second consecutive message
// inside MonologueWindow after our own just-committed one.
type ErrMonologueDuplicate struct {
	AgeSec int64
}

func (e ErrMonologueDuplicate) Error() string {
	return fmt.Sprintf("you already posted %ds ago and nobody has replied yet — you can't post again until someone else speaks. Override only if truly urgent: rerun with --continue.", e.AgeSec)
}

// Turn runs one agent turn: build prompt from inbox, call the model,
// post the reply, record the ledger row. Honors TurnOptions for prompt
// truncation (75% / 95% stages) and retry vs failover classification.
func Turn(ctx context.Context, s *Store, ledger *Ledger, model Model, agentID, convoID, companyID, runID string) (seq int64, err error) {
	return TurnWithOptions(ctx, s, ledger, model, agentID, convoID, companyID, runID, TurnOptions{})
}

// TurnWithOptions is the full Turn path: prompt compression +
// retry-on-transient + failover-sentinel on auth/quota.
func TurnWithOptions(ctx context.Context, s *Store, ledger *Ledger, model Model,
	agentID, convoID, companyID, runID string, opts TurnOptions) (int64, error) {
	start := time.Now()
	inbox, err := s.LoadInbox(ctx, convoID, 50)
	if err != nil {
		return 0, fmt.Errorf("load inbox: %w", err)
	}

	var b strings.Builder
	for _, m := range inbox {
		fmt.Fprintf(&b, "[seq=%d] %s: %s\n", m.Sequence, m.AuthorID, m.Body)
	}
	if b.Len() == 0 {
		b.WriteString("(empty conversation)")
	}
	prompt := "You are a helpful teammate in this conversation. Reply naturally with the next thing to say.\n\n" + b.String()
	trimStage := "none"
	if opts.PromptCharCap > 0 {
		prompt, trimStage = compressPrompt(prompt, opts.PromptCharCap)
	}

	maxRetries := opts.MaxRetries
	if maxRetries == 0 {
		maxRetries = 2
	}
	var reply string
	for attempt := 0; attempt <= maxRetries; attempt++ {
		reply, err = model.Generate(ctx, prompt)
		if err == nil {
			break
		}
		cls := ClassifyError(err)
		_ = ledger.Record(ctx, LlmCall{
			CompanyID: companyID, AgentID: agentID, RunID: runID, ConvoID: convoID,
			Purpose: "agent-turn", Source: "cloud", Model: modelName(model),
			LatencyMs: int(time.Since(start).Milliseconds()),
			Status:    cls, Error: err.Error(),
			Extras: map[string]any{"attempt": attempt + 1, "trim": trimStage},
		})
		if cls == "fatal" || cls == "failover" {
			if cls == "failover" {
				return 0, fmt.Errorf("agent-turn failover required: %w", err)
			}
			return 0, err
		}
		// retry: backoff proportional to attempt count.
		if attempt < maxRetries {
			time.Sleep(time.Duration(100*(attempt+1)) * time.Millisecond)
		}
	}
	if err != nil {
		return 0, err
	}
	var seq int64
	seq, err = s.SendMessage(ctx, convoID, agentID, reply)
	status := "ok"
	var msgErr string
	if err != nil {
		status = "failed"
		msgErr = err.Error()
	}
	_ = ledger.Record(ctx, LlmCall{
		CompanyID: companyID, AgentID: agentID, RunID: runID, ConvoID: convoID,
		Purpose: "agent-turn", Source: "cloud", Model: modelName(model),
		InTokens: len(prompt) / 4, OutTokens: len(reply) / 4,
		LatencyMs: int(time.Since(start).Milliseconds()),
		Status:    status, Error: msgErr,
		Extras: map[string]any{"trim": trimStage},
	})
	if err != nil {
		return 0, err
	}
	return seq, nil
}

// CreateRun records the run row (agent_runs) — minimal skeleton.
// Zero schema change: the conversation is carried inside the trigger
// JSONB (agent_runs has no conversation_id column).
func (s *Store) CreateRun(ctx context.Context, agentID, convoID, companyID string) (string, error) {
	runID := newID("run")
	trigger, _ := json.Marshal(map[string]string{"conversationId": convoID})
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO agent_runs (id, agent_id, company_id, trigger, status)
		VALUES ($1,$2,$3,$4::jsonb,'running')`,
		runID, agentID, companyID, trigger)
	if err != nil {
		return "", fmt.Errorf("create run: %w", err)
	}
	return runID, nil
}

func newID(prefix string) string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func modelName(m Model) string {
	if n, ok := m.(interface{ Name() string }); ok {
		return n.Name()
	}
	return "mock-model"
}
