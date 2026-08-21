// In-process AgentRuntimeClient — talks to the local Store / Redis
// directly. The agent loop uses this when it lives in the same
// process as the runtime (no JWT, no HTTP round-trip).
//
// Mirrors server/src/agents/runtime/inproc-client.ts.
package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// InProcRuntimeClient is the in-process implementation.
type InProcRuntimeClient struct {
	Store Store
	Redis RedisOps
	Now   func() time.Time
}

// NewInProcRuntimeClient wires the local Store + Redis as the runtime
// client. Pass time.Now for tests to inject a fake clock.
func NewInProcRuntimeClient(store Store, redis RedisOps) *InProcRuntimeClient {
	return &InProcRuntimeClient{Store: store, Redis: redis, Now: time.Now}
}

// --- Read agent state -----------------------------------------------------

func (c *InProcRuntimeClient) LoadPersona(ctx context.Context, agentID string) (*Persona, error) {
	p, err := c.Store.LoadPersona(ctx, agentID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, nil
	}
	return &Persona{
		ID:        p.ID,
		CompanyID: p.CompanyID,
		Name:      p.Name,
		Role:      p.Role,
		Status:    p.Status,
	}, nil
}

func (c *InProcRuntimeClient) GetConversationCompanyID(ctx context.Context, convoID string) (string, error) {
	id, err := c.Store.ConversationCompanyID(ctx, convoID)
	if err != nil {
		return "", err
	}
	return id, nil
}

func (c *InProcRuntimeClient) LoadInbox(ctx context.Context, agentID string) ([]InboxMessage, error) {
	rows, err := c.Store.LoadAgentInbox(ctx, agentID)
	if err != nil {
		return nil, err
	}
	out := make([]InboxMessage, 0, len(rows))
	for _, r := range rows {
		out = append(out, InboxMessage{
			ID:             r.ID,
			ConversationID: r.ConversationID,
			AuthorID:       r.AuthorID,
			AuthorName:     r.AuthorName,
			Body:           r.Body,
			Kind:           r.Kind,
			Sequence:       r.Sequence,
		})
	}
	return out, nil
}

func (c *InProcRuntimeClient) LoadMemory(ctx context.Context, agentID, queryText string, opts MemoryLimits) ([]MemoryRow, error) {
	total := opts.Total
	if total <= 0 {
		total = 20
	}
	rows, err := c.Store.LoadAgentMemory(ctx, agentID, queryText, total)
	if err != nil {
		return nil, err
	}
	out := make([]MemoryRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, MemoryRow{
			ID:        r.ID,
			About:     r.About,
			Kind:      r.Kind,
			Body:      r.Body,
			CreatedAt: r.CreatedAt,
		})
	}
	return out, nil
}

func (c *InProcRuntimeClient) LoadContext(ctx context.Context, agentID string, convoIDs []string) ([]ContextRow, error) {
	rows, err := c.Store.LoadAgentContext(ctx, convoIDs)
	if err != nil {
		return nil, err
	}
	out := make([]ContextRow, 0, len(rows))
	for _, r := range rows {
		cr := ContextRow{ConversationID: r.ConversationID}
		for _, m := range r.Messages {
			cr.Messages = append(cr.Messages, ContextMessage{
				ID:       m.ID,
				Sequence: m.Sequence,
				AuthorID: m.AuthorID,
				Body:     m.Body,
				Kind:     m.Kind,
			})
		}
		out = append(out, cr)
	}
	return out, nil
}

func (c *InProcRuntimeClient) LoadClimate(ctx context.Context, agentID string) ([]ClimateRow, error) {
	rows, err := c.Store.LoadClimate(ctx, agentID)
	if err != nil {
		return nil, err
	}
	out := make([]ClimateRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, ClimateRow{
			AboutID:   r.AboutID,
			Affinity:  r.Affinity,
			Trust:     r.Trust,
			LastNote:  r.LastNote,
			UpdatedAt: r.UpdatedAt,
		})
	}
	return out, nil
}

func (c *InProcRuntimeClient) LoadSkillsIndex(ctx context.Context, agentID string) ([]SkillIndexEntry, error) {
	rows, err := c.Store.SkillFiles(ctx, agentID)
	if err != nil {
		return nil, err
	}
	out := make([]SkillIndexEntry, 0, len(rows))
	for _, r := range rows {
		out = append(out, SkillIndexEntry{Name: r.Name, Description: r.Description, Path: r.Path})
	}
	return out, nil
}

func (c *InProcRuntimeClient) LoadFaces(ctx context.Context, participantIDs []string) ([]FaceRow, error) {
	rows, err := c.Store.LoadFaces(ctx, participantIDs)
	if err != nil {
		return nil, err
	}
	out := make([]FaceRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, FaceRow{ID: r.ID, Name: r.Name, Role: r.Role, AvatarURL: r.AvatarURL})
	}
	return out, nil
}

// --- Identity -------------------------------------------------------------

func (c *InProcRuntimeClient) BuildSystemPrompt(ctx context.Context, agentID string) (string, error) {
	// The Go side composes a compact prompt from persona + skills +
	// roster. The full Node parity (IDENTITY.md / SOUL.md / global
	// rules merge) is a documented P1 gap; for now we synthesize the
	// minimum the loop needs to act.
	p, err := c.LoadPersona(ctx, agentID)
	if err != nil || p == nil {
		return "", err
	}
	skills, _ := c.LoadSkillsIndex(ctx, agentID)
	var b strings.Builder
	fmt.Fprintf(&b, "You are %s (id=%s, company=%s).\n", p.Name, p.ID, p.CompanyID)
	if p.Role != nil {
		fmt.Fprintf(&b, "Role: %s\n", *p.Role)
	}
	if len(skills) > 0 {
		b.WriteString("Skills:\n")
		for _, s := range skills {
			fmt.Fprintf(&b, "  - %s — %s\n", s.Name, s.Description)
		}
	}
	return b.String(), nil
}

// --- Status + presence ----------------------------------------------------

func (c *InProcRuntimeClient) SetStatus(ctx context.Context, agentID string, status AgentStatus) error {
	return c.Store.SetParticipantStatus(ctx, agentID, string(status))
}

func (c *InProcRuntimeClient) HeartbeatStatus(ctx context.Context, agentID string, status AgentStatus) error {
	// Mirrors Node heartbeatStatus: same SetParticipantStatus write —
	// the table is a participant row, no separate heartbeat column.
	return c.Store.SetParticipantStatus(ctx, agentID, string(status))
}

func (c *InProcRuntimeClient) PublishTyping(ctx context.Context, convoID, agentID string, done bool, companyID string) error {
	if c.Redis == nil {
		return nil
	}
	payload, _ := json.Marshal(map[string]any{
		"type":           "typing",
		"conversationId": convoID,
		"agentId":        agentID,
		"companyId":      companyID,
		"done":           done,
		"ts":             c.Now().UnixMilli(),
	})
	return c.Redis.Publish(ctx, "cumora:typing", string(payload))
}

// --- Thinking claim -------------------------------------------------------

func (c *InProcRuntimeClient) MarkThinking(ctx context.Context, agentID string, convoIDs []string, ttlSec int) error {
	if c.Redis == nil || len(convoIDs) == 0 {
		return nil
	}
	if ttlSec <= 0 {
		ttlSec = 60
	}
	ttl := time.Duration(ttlSec) * time.Second
	now := float64(c.Now().UnixMilli())
	for _, cid := range convoIDs {
		key := thinkingKeyForClient(cid)
		_, _ = c.Redis.ZAddNX(ctx, key, now, agentID)
		_ = c.Redis.Expire(ctx, key, ttl)
	}
	return nil
}

func (c *InProcRuntimeClient) UnmarkThinking(ctx context.Context, agentID string, convoIDs []string) error {
	if c.Redis == nil {
		return nil
	}
	for _, cid := range convoIDs {
		_, _ = c.Redis.ZRem(ctx, thinkingKeyForClient(cid), agentID)
	}
	return nil
}

func (c *InProcRuntimeClient) PeekThinking(ctx context.Context, convoID string) ([]ThinkingClaim, error) {
	if c.Redis == nil {
		return nil, nil
	}
	zs, err := c.Redis.ZRangeWithScores(ctx, thinkingKeyForClient(convoID))
	if err != nil {
		return nil, err
	}
	out := make([]ThinkingClaim, 0, len(zs))
	for _, z := range zs {
		aid, _ := z.Member.(string)
		if aid == "" {
			continue
		}
		out = append(out, ThinkingClaim{AgentID: aid, ClaimedAt: int64(z.Score)})
	}
	return out, nil
}

// thinkingKeyForClient mirrors Server.thinkingKey for the in-proc path.
func thinkingKeyForClient(conversationID string) string {
	return "cumora:thinking:" + conversationID
}

// --- Worklog dedup --------------------------------------------------------

func (c *InProcRuntimeClient) ClaimWork(ctx context.Context, args ClaimWorkArgs) (ClaimWorkResult, error) {
	if c.Redis == nil {
		return ClaimWorkResult{Accepted: true}, nil
	}
	ttl := time.Duration(args.TTLSec) * time.Second
	if ttl <= 0 {
		ttl = ClaimWorkTTL
	}
	key := worklogKeyForClient(args.ScopeKey, args.TaskType)
	now := float64(c.Now().UnixMilli())
	ok, err := c.Redis.SetNX(ctx, key, args.AgentID, ttl)
	if err != nil {
		return ClaimWorkResult{}, err
	}
	if ok {
		return ClaimWorkResult{Accepted: true}, nil
	}
	holder, _ := c.Redis.GetDel(ctx, key)
	existing := &WorklogEntry{
		ScopeKey:  args.ScopeKey,
		TaskType:  args.TaskType,
		Subject:   args.Subject,
		AgentID:   holder,
		StartedAt: int64(now),
	}
	_ = c.Redis.Set(ctx, key, holder, ttl)
	return ClaimWorkResult{Accepted: false, Existing: existing}, nil
}

func (c *InProcRuntimeClient) ReleaseWork(ctx context.Context, args ReleaseWorkArgs) error {
	if c.Redis == nil {
		return nil
	}
	key := worklogKeyForClient(args.ScopeKey, args.TaskType)
	holder, _ := c.Redis.Get(ctx, key)
	if holder == args.AgentID {
		_ = c.Redis.Del(ctx, key)
	}
	return nil
}

func (c *InProcRuntimeClient) PeekWorklog(ctx context.Context, scopeKey string) ([]WorklogEntry, error) {
	if c.Redis == nil {
		return nil, nil
	}
	out := []WorklogEntry{}
	for _, t := range []WorkTaskType{WorkWebSearch, WorkDocDraft, WorkImageGen, WorkPoll, WorkDispatch, WorkGeneric} {
		key := worklogKeyForClient(scopeKey, t)
		holder, _ := c.Redis.Get(ctx, key)
		if holder == "" {
			continue
		}
		out = append(out, WorklogEntry{
			ScopeKey: scopeKey,
			TaskType: t,
			Subject:  "",
			AgentID:  holder,
		})
	}
	return out, nil
}

func (c *InProcRuntimeClient) HumanRecentlyActive(ctx context.Context, companyID string, windowMinutes int) (bool, error) {
	if windowMinutes <= 0 {
		windowMinutes = 10
	}
	// Server-side DB fact; the in-proc variant conservatively returns
	// true (the BYOA daemon never builds triage requests itself).
	return true, nil
}

func worklogKeyForClient(scopeKey string, t WorkTaskType) string {
	return "cumora:worklog:" + scopeKey + ":" + string(t)
}

// --- Observability --------------------------------------------------------

func (c *InProcRuntimeClient) CreateRun(ctx context.Context, args CreateRunArgs) (string, error) {
	companyID := args.CompanyID
	if companyID == "" {
		// best-effort fallback: resolve from agent
		if cid, err := c.Store.AgentCompany(ctx, args.AgentID); err == nil {
			companyID = cid
		}
	}
	runID, err := c.Store.CreateRun(ctx, args.AgentID, "", companyID)
	if err != nil {
		return "", err
	}
	if len(args.InputMessageIDs) > 0 || args.InboxCount > 0 || args.Fingerprint != "" {
		_ = c.Store.TouchAgentRun(ctx, runID)
	}
	return runID, nil
}

func (c *InProcRuntimeClient) RecordEvent(ctx context.Context, ev RecordEventArgs) error {
	level := ev.Level
	if level == "" {
		level = "info"
	}
	return c.Store.RecordAgentEvent(ctx, ev.RunID, ev.AgentID, ev.CompanyID,
		ev.Kind, level, ev.Title, ev.Data, ev.Stage)
}

func (c *InProcRuntimeClient) FinishRun(ctx context.Context, args FinishRunArgs) error {
	model := args.Model
	if args.Usage != nil {
		// Pin the cost cache key off the model name; deeper usage
		// mapping lives behind the LlmCall surface (Node llm-calls).
		if model == "" {
			model = "unknown"
		}
	}
	return c.Store.FinishAgentRun(ctx, args.RunID, args.Status, args.Summary,
		args.Error, args.ToolCallCount, args.TokenCount, model)
}

func (c *InProcRuntimeClient) PostSystemNotice(ctx context.Context, args PostSystemNoticeArgs) (bool, error) {
	cid := args.CompanyID
	if cid == "" {
		if id, err := c.Store.AgentCompany(ctx, args.AgentID); err == nil {
			cid = id
		}
	}
	ttl := time.Duration(args.DedupeTTLSec) * time.Second
	if ttl <= 0 {
		ttl = time.Hour
	}
	return c.Store.PostSystemNotice(ctx, args.ConversationID, cid, args.AgentID,
		args.NoticeKind, args.Text, args.DedupeKey, ttl)
}

// --- Steering busy heartbeat ----------------------------------------------

func (c *InProcRuntimeClient) RecordBusyHeartbeat(ctx context.Context, agentID string, ttlSec int) error {
	if c.Redis == nil {
		return nil
	}
	if ttlSec <= 0 {
		ttlSec = 5
	}
	ttl := time.Duration(ttlSec) * time.Second
	key := "cumora:busy:" + agentID
	if err := c.Redis.Set(ctx, key, fmt.Sprint(c.Now().UnixMilli()), ttl); err != nil {
		return err
	}
	return nil
}

// --- Compile-time guard ---------------------------------------------------

var _ AgentRuntimeClient = (*InProcRuntimeClient)(nil)
var _ = errors.New // keep errors import for downstream method bodies