package runtime

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
	"github.com/cuczhangyi/go-cumora/server-go/internal/infra"
)

// Adapters bridging the runtime HTTP surface to the agent package's
// Store/Ledger (the inproc-client analogue).

type StoreAdapter struct {
	Store *agent.Store
	// Redis backs the seen/hold/compose-anchor + worklog paths the CLI
	// needs; the runtime Server.Redis may be the same instance.
	Redis *infra.Redis
}

var _ Store = (*StoreAdapter)(nil)
var _ CliRunner = (*StoreAdapter)(nil)
var _ WorkOps = (*StoreAdapter)(nil)
var _ TriageOps = (*StoreAdapter)(nil)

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
			ID: r.ID, ConversationID: r.ConversationID, AuthorID: r.AuthorID,
			AuthorName: r.AuthorName, Body: r.Body, Kind: r.Kind, Sequence: r.Sequence,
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
	return &PersonaWire{ID: p.ID, CompanyID: p.CompanyID, Name: p.Name, Role: p.Role, Status: p.Status}, nil
}

func (a *StoreAdapter) ConversationCompanyID(ctx context.Context, convoID string) (string, error) {
	return a.Store.ConversationCompanyID(ctx, convoID)
}

func (a *StoreAdapter) IsConversationMember(ctx context.Context, convoID, agentID, companyID string) (bool, error) {
	return a.Store.IsConversationMember(ctx, convoID, agentID, companyID)
}

func (a *StoreAdapter) LoadAgentContext(ctx context.Context, convoIDs []string) ([]ContextWire, error) {
	rows, err := a.Store.LoadAgentContext(ctx, convoIDs)
	if err != nil {
		return nil, err
	}
	out := make([]ContextWire, 0, len(rows))
	for _, c := range rows {
		w := ContextWire{ConversationID: c.ConversationID, Messages: make([]MessageWire, 0, len(c.Messages))}
		for _, m := range c.Messages {
			w.Messages = append(w.Messages, MessageWire{ID: m.ID, Sequence: m.Sequence, AuthorID: m.AuthorID, Body: m.Body, Kind: m.Kind})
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
		out = append(out, MemoryWire{ID: m.ID, About: *about, Kind: m.Kind, Body: m.Body, CreatedAt: m.CreatedAt})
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

// RunCli executes one cumora subcommand for the pinned agent (the
// minimal cloud-side action surface: reply / inbox / status / glance).
// The full 6000-line cli.ts protocol remains a documented P0 gap.
func (a *StoreAdapter) RunCli(ctx context.Context, agentID string, argv []string) (CliResult, error) {
	// argv shape: [--as, <agent>, <command>, ...] (buildRuntimeArgv
	// parity). Resolve the pinned agentId from the flag (defensive: the
	// handler already injected it; trust the flag over the raw value).
	pinned := agentID
	rest := argv
	if len(rest) >= 2 && rest[0] == "--as" {
		pinned = rest[1]
		rest = rest[2:]
	}
	if len(rest) == 0 {
		return CliResult{Text: "usage: cumora --as <agent> <command>", ExitCode: 1}, nil
	}
	cmd := rest[0]
	switch cmd {
	case "reply":
		if len(rest) < 3 {
			return CliResult{Text: "reply <conversationId> <body>", ExitCode: 1}, nil
		}
		convoID := rest[1]
		body := strings.Join(rest[2:], " ")
		flags := agent.ReplyFlags{}
		for _, a := range rest {
			switch a {
			case "--send-anyway":
				flags.SendAnyway = true
			case "--continue", "--also":
				flags.Continue = true
			}
		}
		res, err := agent.Reply(ctx, a.Store, a.Redis, pinned, convoID, body, flags)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1, Ok: false}, nil
		}
		if res.ExitCode != 0 {
			return CliResult{Text: res.HeldReason, ExitCode: res.ExitCode, Ok: false}, nil
		}
		return CliResult{Text: fmt.Sprintf("posted (seq=%d)", res.Seq), ExitCode: 0, Ok: true}, nil
	case "inbox":
		text, err := agent.Inbox(ctx, a.Store, pinned, "", false)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1, Ok: false}, nil
		}
		return CliResult{Text: text, ExitCode: 0, Ok: true}, nil
	case "status":
		text, err := agent.Status(ctx, a.Store, pinned, false)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1, Ok: false}, nil
		}
		return CliResult{Text: text, ExitCode: 0, Ok: true}, nil
	case "glance":
		text, err := agent.Glance(ctx, a.Store, a.Redis, pinned, "", false)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1, Ok: false}, nil
		}
		return CliResult{Text: text, ExitCode: 0, Ok: true}, nil
	default:
		return CliResult{Text: fmt.Sprintf("unknown cumora subcommand %q", cmd), ExitCode: 1, Ok: false}, nil
	}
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
	})
}
