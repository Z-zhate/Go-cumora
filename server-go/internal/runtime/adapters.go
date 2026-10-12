package runtime

import (
	"context"
	"strings"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
	"github.com/cuczhangyi/go-cumora/server-go/internal/document"
	"github.com/cuczhangyi/go-cumora/server-go/internal/infra"
)

// Adapters bridging the runtime HTTP surface to the agent package's
// Store/Ledger (the inproc-client analogue).

type StoreAdapter struct {
	Store *agent.Store
	// Redis backs the seen/hold/compose-anchor + worklog paths the CLI
	// needs; the runtime Server.Redis may be the same instance.
	Redis *infra.Redis
	// DocRooms seeds document bodies (doc create / reply --attach of
	// .md/.txt files); nil skips seeding.
	DocRooms *document.Manager
}

var _ Store = (*StoreAdapter)(nil)
var _ CliRunner = (*StoreAdapter)(nil)
var _ WorkOps = (*StoreAdapter)(nil)
var _ TriageOps = (*StoreAdapter)(nil)

// NewStoreAdapter wires the agent.Store + infra.Redis as the runtime
// Store / RedisOps surface. The runtime Server uses the same
// adapter for its /runtime/* endpoints; the InProcRuntimeClient uses
// it as its Store implementation.
func NewStoreAdapter(store *agent.Store, redis *infra.Redis, _ any) Store {
	return &StoreAdapter{Store: store, Redis: redis}
}

func (a *StoreAdapter) LoadInbox(ctx context.Context, convoID string, limit int) ([]any, error) {
	rows, err := a.Store.LoadInbox(ctx, convoID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]any, len(rows))
	for i, r := range rows {
		out[i] = map[string]any{
			"sequence": r.Sequence, "authorId": r.AuthorID, "body": r.Body, "kind": r.Kind,
		}
	}
	return out, nil
}

func (a *StoreAdapter) LoadAgentInbox(ctx context.Context, agentID string) ([]InboxWire, error) {
	rows, err := a.Store.LoadAgentInbox(ctx, agentID)
	if err != nil {
		return nil, err
	}
	out := make([]InboxWire, 0, len(rows))
	for _, r := range rows {
		out = append(out, InboxWire{
			ID: r.ID, ConversationID: r.ConversationID, CompanyID: r.CompanyID,
			ConversationTitle: r.ConversationTitle, ConversationKind: r.ConversationKind,
			ConversationTopic: r.ConversationTopic, AuthorID: r.AuthorID, AuthorKind: r.AuthorKind,
			AuthorName: r.AuthorName, Body: r.Body, Kind: r.Kind, Sequence: r.Sequence,
			CreatedAt: r.CreatedAt, Attachment: r.Attachment, QuotedMessageID: r.QuotedMessageID,
			Quoted: r.Quoted,
		})
	}
	return out, nil
}

func (a *StoreAdapter) CreateRun(ctx context.Context, agentID, convoID, companyID string) (string, error) {
	return a.Store.CreateRun(ctx, agentID, convoID, companyID)
}
func (a *StoreAdapter) LoadPersona(ctx context.Context, agentID string) (*PersonaWire, error) {
	p, err := a.Store.LoadPersona(ctx, agentID)
	if err != nil || p == nil {
		return nil, err
	}
	role := ""
	if p.Role != nil {
		role = *p.Role
	}
	return &PersonaWire{ID: p.ID, CompanyID: p.CompanyID, Name: p.Name, Role: role, Style: p.Style, Model: p.Model, Status: p.Status}, nil
}

func (a *StoreAdapter) LoadAgenda(ctx context.Context, agentID, companyID string) (agent.AgentAgenda, error) {
	return a.Store.LoadAgenda(ctx, agentID, companyID, time.Now())
}

func (a *StoreAdapter) ConversationCompanyID(ctx context.Context, convoID string) (string, error) {
	return a.Store.ConversationCompanyID(ctx, convoID)
}

func (a *StoreAdapter) IsConversationMember(ctx context.Context, convoID, agentID, companyID string) (bool, error) {
	return a.Store.IsConversationMember(ctx, convoID, agentID, companyID)
}

func (a *StoreAdapter) LoadAgentContext(ctx context.Context, agentID string, convoIDs []string) ([]ContextWire, error) {
	rows, err := a.Store.LoadAgentContextFlat(ctx, agentID, convoIDs)
	if err != nil {
		return nil, err
	}
	out := make([]ContextWire, 0, len(rows))
	for _, r := range rows {
		w := ContextWire{
			ID: r.ID, ConversationID: r.ConversationID, CompanyID: r.CompanyID,
			ConversationTitle: r.ConversationTitle, ConversationKind: r.ConversationKind,
			ConversationTopic: r.ConversationTopic, AuthorID: r.AuthorID, AuthorKind: r.AuthorKind,
			AuthorName: r.AuthorName, Body: r.Body, Kind: r.Kind, Sequence: r.Sequence,
			CreatedAt: r.CreatedAt, Attachment: r.Attachment, QuotedMessageID: r.QuotedMessageID,
			Quoted: r.Quoted, ProjectName: r.ProjectName, IsUnread: r.IsUnread, IsSelf: r.IsSelf,
			HumanReactedAt: r.HumanReactedAt, HumanLastReadAt: r.HumanLastReadAt,
		}
		w.Reactions = make([]ContextReactionWire, 0, len(r.Reactions))
		for _, reaction := range r.Reactions {
			w.Reactions = append(w.Reactions, ContextReactionWire{Emoji: reaction.Emoji, Users: reaction.Users})
		}
		out = append(out, w)
	}
	return out, nil
}

func (a *StoreAdapter) RecordAgentEvent(ctx context.Context, runID, agentID, companyID, kind, level, title string, data map[string]any, stage string) error {
	return a.Store.RecordAgentEvent(ctx, runID, agentID, companyID, kind, level, title, data, stage)
}

func (a *StoreAdapter) TouchAgentRun(ctx context.Context, runID string) error {
	return a.Store.TouchAgentRun(ctx, runID)
}

func (a *StoreAdapter) FinishAgentRun(ctx context.Context, runID, status, summary, errorMsg string, toolCallCount, tokenCount int, model string) error {
	return a.Store.FinishAgentRun(ctx, runID, status, summary, errorMsg, toolCallCount, tokenCount, model)
}

func (a *StoreAdapter) SetParticipantStatus(ctx context.Context, agentID, status string) error {
	return a.Store.SetParticipantStatus(ctx, a.Redis, agentID, status)
}

func (a *StoreAdapter) MarkConversationRead(ctx context.Context, agentID, convoID, upToMessageID string) error {
	return a.Store.MarkConversationRead(ctx, agentID, convoID, upToMessageID)
}

func (a *StoreAdapter) PostSystemNotice(ctx context.Context, convoID, companyID, agentID, noticeKind, text, dedupeKey string, dedupeTTL time.Duration) (bool, error) {
	return a.Store.PostSystemNotice(ctx, a.Redis, convoID, companyID, agentID, noticeKind, text, dedupeKey, dedupeTTL)
}

func (a *StoreAdapter) LoadAgentMemory(ctx context.Context, agentID, queryText string, limit int) ([]MemoryWire, error) {
	rows, err := a.Store.MemoryList(ctx, agentID, queryText, "", limit)
	if err != nil {
		return nil, err
	}
	out := make([]MemoryWire, 0, len(rows))
	for _, m := range rows {
		about := m.About
		if about == nil {
			about = new(string)
		}
		out = append(out, MemoryWire{ID: m.ID, About: *about, Kind: m.Kind, Body: m.Body, Pinned: m.Pinned, CreatedAt: m.CreatedAt})
	}
	return out, nil
}

func (a *StoreAdapter) LoadClimate(ctx context.Context, agentID string) ([]ClimateWire, error) {
	rows, err := a.Store.ClimateList(ctx, agentID)
	if err != nil {
		return nil, err
	}
	out := make([]ClimateWire, 0, len(rows))
	for _, c := range rows {
		out = append(out, ClimateWire{AboutID: c.AboutID, Affinity: c.Affinity, Trust: c.Trust, LastNote: c.LastNote, UpdatedAt: c.UpdatedAt})
	}
	return out, nil
}

func (a *StoreAdapter) LoadFaces(ctx context.Context, participantIDs []string) ([]FaceWire, error) {
	rows, err := a.Store.Faces(ctx, participantIDs)
	if err != nil {
		return nil, err
	}
	out := make([]FaceWire, 0, len(rows))
	for _, f := range rows {
		out = append(out, FaceWire{ID: f.ID, Name: f.Name, Role: f.Role, AvatarURL: f.AvatarURL})
	}
	return out, nil
}

func (a *StoreAdapter) SkillFiles(ctx context.Context, agentID string) ([]SkillWire, error) {
	rows, err := a.Store.SkillFiles(ctx, agentID)
	if err != nil {
		return nil, err
	}
	out := make([]SkillWire, 0, len(rows))
	for _, s := range rows {
		name, desc := parseSkillFrontmatter(s.Body)
		out = append(out, SkillWire{Name: name, Description: desc, Path: s.Path})
	}
	return out, nil
}

func (a *StoreAdapter) AgentCompany(ctx context.Context, agentID string) (string, error) {
	return a.Store.AgentCompany(ctx, agentID)
}

func (a *StoreAdapter) AgentStatuses(ctx context.Context, companyID string) ([]StatusWire, error) {
	rows, err := a.Store.AgentStatuses(ctx, companyID)
	if err != nil {
		return nil, err
	}
	out := make([]StatusWire, 0, len(rows))
	for _, r := range rows {
		out = append(out, StatusWire{ID: r.ID, Name: r.Name, Status: r.Status, Kind: r.Kind})
	}
	return out, nil
}

func (a *StoreAdapter) BuildTeamRosterText(ctx context.Context, companyID, selfID string) (string, error) {
	return a.Store.BuildTeamRosterText(ctx, companyID, selfID)
}

// RunCli executes one cgpool subcommand through the unified CLI
// dispatcher (climain.go). The full cli.ts protocol remains a
// documented P0 gap; every dispatched command is a faithful port.
func (a *StoreAdapter) RunCli(ctx context.Context, agentID string, argv []string) (CliResult, error) {
	companyID, _ := a.Store.AgentCompany(ctx, agentID)
	// argv arrives as [--as, <agent>, <command>, ...] (buildRuntimeArgv
	// parity). Strip the flag — the JWT already pinned the identity.
	rest := argv
	if len(rest) >= 2 && rest[0] == "--as" {
		rest = rest[2:]
	}
	res, err := agent.RunCLI(ctx, &agent.CliEnv{
		Store:     a.Store,
		Redis:     a.Redis,
		AgentID:   agentID,
		CompanyID: companyID,
		DocRooms:  a.DocRooms,
	}, rest)
	if err != nil {
		return CliResult{}, err
	}
	return CliResult{Text: res.Text, ExitCode: res.ExitCode, Ok: res.Ok, SideEffects: convertSideEffects(res.SideEffects)}, nil
}

func convertSideEffects(in []agent.CliSideEffect) []map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(in))
	for _, effect := range in {
		out = append(out, map[string]any(effect))
	}
	return out
}

func (a *StoreAdapter) ClaimWork(ctx context.Context, scopeKey, agentID, taskType, subject string, ttl time.Duration) (WorkClaimResult, error) {
	res, err := agent.ClaimWork(ctx, a.Redis, scopeKey, agentID, taskType, subject, ttl)
	if err != nil {
		return WorkClaimResult{}, err
	}
	out := WorkClaimResult{Accepted: res.Accepted}
	if res.Existing != nil {
		out.Existing = &WorklogWire{AgentID: res.Existing.AgentID, TaskType: res.Existing.TaskType, Subject: res.Existing.Subject, StartedAt: res.Existing.StartedAt}
	}
	return out, nil
}

func (a *StoreAdapter) ReleaseWork(ctx context.Context, scopeKey, agentID, taskType, subject string) {
	agent.ReleaseWork(ctx, a.Redis, scopeKey, agentID, taskType, subject)
}

func (a *StoreAdapter) RecordTriage(ctx context.Context, agentID, companyID, source, model string, actionable bool, reason string) error {
	return a.Store.RecordTriage(ctx, agentID, companyID, source, model, actionable, reason)
}

// parseSkillFrontmatter extracts name + description from a SKILL.md
// frontmatter block (minimal frontmatter parser parity).
func parseSkillFrontmatter(body string) (name, description string) {
	if !strings.HasPrefix(body, "---") {
		return "", ""
	}
	rest := strings.TrimPrefix(body, "---")
	end := strings.Index(rest, "---")
	if end < 0 {
		return "", ""
	}
	for _, line := range strings.Split(rest[:end], "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "name:") {
			name = strings.TrimSpace(strings.TrimPrefix(line, "name:"))
		}
		if strings.HasPrefix(line, "description:") {
			description = strings.TrimSpace(strings.TrimPrefix(line, "description:"))
		}
	}
	return name, description
}

type LedgerAdapter struct {
	Ledger *agent.Ledger
}

var _ Ledger = (*LedgerAdapter)(nil)

func (a *LedgerAdapter) Record(ctx context.Context, agentID, companyID string, call LlmCallWire) error {
	return a.Ledger.Record(ctx, agent.LlmCall{
		AgentID:   agentID,
		CompanyID: companyID,
		RunID:     call.RunID,
		ConvoID:   call.ConversationID,
		Purpose:   call.Purpose,
		Source:    call.Source,
		Model:     call.Model,
		Status:    call.Status,
		Error:     call.Error,
		LatencyMs: call.LatencyMs,
		InTokens:  call.Usage.InputTokens,
		OutTokens: call.Usage.OutputTokens,
		Reasoning: call.Usage.ReasoningTokens,
		// Carry the cache counters + measured flag so pod rows match the shape
		// the Node ledger writes (they were silently dropped here).
		CachedInTokens:   call.Usage.CachedInputTokens,
		CacheCreateTokens: call.Usage.CacheCreationTokens,
		Measured:         call.Usage.Measured,
		Extras:           call.Extras,
	})
}

// WorkspaceXxx methods back the /runtime/fs/* endpoints. They pass
// through to the agent Store (which owns the workspace surface).

func (a *StoreAdapter) WorkspaceListDir(ctx context.Context, agentID, dir string) ([]FuseEntryWire, error) {
	rows, err := a.Store.WorkspaceListDir(ctx, agentID, dir)
	if err != nil {
		return nil, err
	}
	out := make([]FuseEntryWire, 0, len(rows))
	for _, r := range rows {
		out = append(out, FuseEntryWire{Name: r.Name, IsDir: r.IsDir})
	}
	return out, nil
}

func (a *StoreAdapter) WorkspaceRead(ctx context.Context, agentID, path string) (string, error) {
	return a.Store.WorkspaceRead(ctx, agentID, path)
}

func (a *StoreAdapter) WorkspaceWrite(ctx context.Context, agentID, path, body, companyID string) error {
	return a.Store.WorkspaceWrite(ctx, agentID, path, body, companyID)
}

func (a *StoreAdapter) WorkspaceDelete(ctx context.Context, agentID, path string) error {
	return a.Store.WorkspaceDelete(ctx, agentID, path)
}

func (a *StoreAdapter) WorkspaceStat(ctx context.Context, agentID, path string) (FuseStatWire, error) {
	s, err := a.Store.WorkspaceStat(ctx, agentID, path)
	if err != nil {
		return FuseStatWire{}, err
	}
	return FuseStatWire{Exists: s.Exists, IsDir: s.IsDir, Size: s.Size}, nil
}
