// Package runtime's client side: the AgentRuntimeClient surface the
// agent loop talks to. Mirrors server/src/agents/runtime/client.ts —
// shape-for-shape parity so the same Go agent loop can run in-process
// (against the same DB / Redis) or over HTTP (against the cumora-server
// `/runtime/*` endpoints, JWT-pinned).
package runtime

import (
	"context"
	"time"
)

// AgentStatus is the persona-status pill the UI renders.
type AgentStatus string

const (
	StatusAvail    AgentStatus = "avail"
	StatusWorking  AgentStatus = "working"
	StatusThinking AgentStatus = "thinking"
	StatusWaiting  AgentStatus = "waiting"
	StatusResting  AgentStatus = "resting"
)

// WorkTaskType is the worklog dedup axis (Node WorkTaskType union).
type WorkTaskType string

const (
	WorkWebSearch WorkTaskType = "web_search"
	WorkDocDraft  WorkTaskType = "doc_draft"
	WorkImageGen  WorkTaskType = "image_gen"
	WorkPoll      WorkTaskType = "poll"
	WorkDispatch  WorkTaskType = "dispatch"
	WorkGeneric   WorkTaskType = "generic"
)

// Persona is the public persona row (mirrors agent.PersonaRow wire).
type Persona struct {
	ID        string  `json:"id"`
	CompanyID string  `json:"companyId"`
	Name      string  `json:"name"`
	Role      *string `json:"role"`
	Style     string  `json:"style"`
	Model     *string `json:"model"`
	Status    string  `json:"-"`
}

// InboxMessage is one unread row (mirrors InboxWire).
type InboxMessage struct {
	ID             string `json:"id"`
	ConversationID string `json:"conversationId"`
	AuthorID       string `json:"authorId"`
	AuthorName     string `json:"authorName"`
	Body           string `json:"body"`
	Kind           string `json:"kind"`
	Sequence       int64  `json:"sequence"`
}

// MemoryRow is one hybrid memory result (mirrors MemoryWire).
type MemoryRow struct {
	ID        string `json:"id"`
	About     string `json:"about"`
	Kind      string `json:"kind"`
	Body      string `json:"body"`
	CreatedAt any    `json:"createdAt"`
}

// ContextRow is one message row, shape-compatible with Node's
// runtime ContextRow. ContextWire is the server-side alias used by
// Store implementations.
type ContextRow = ContextWire

// ContextMessage remains a compatibility value type for callers that
// only need the compact historical projection.
type ContextMessage struct {
	ID       string `json:"id"`
	Sequence int64  `json:"sequence"`
	AuthorID string `json:"authorId"`
	Body     string `json:"body"`
	Kind     string `json:"kind"`
}

// ClimateRow is one agent_climate row.
type ClimateRow struct {
	AboutID   string  `json:"aboutId"`
	Affinity  float64 `json:"affinity"`
	Trust     float64 `json:"trust"`
	LastNote  string  `json:"lastNote"`
	UpdatedAt any     `json:"updatedAt"`
}

// SkillIndexEntry is the public skills index (name + description only;
// full SKILL.md loaded lazily).
type SkillIndexEntry struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
}

// FaceRow is one portrait.
type FaceRow struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Role      *string `json:"role"`
	AvatarURL *string `json:"avatarUrl"`
}

// WorklogEntry is one in-flight work claim (Node WorklogEntry).
type WorklogEntry struct {
	ScopeKey  string       `json:"scopeKey"`
	TaskType  WorkTaskType `json:"taskType"`
	Subject   string       `json:"subject"`
	AgentID   string       `json:"agentId"`
	StartedAt int64        `json:"startedAt"`
}

// AgentRuntimeClient is the full surface the agent loop needs.
// Mirrors server/src/agents/runtime/client.ts AgentRuntimeClient —
// the InProc impl calls Store / Redis directly; the HTTP impl hits
// the corresponding /runtime/* endpoints with a JWT.
type AgentRuntimeClient interface {
	// Read agent state
	LoadPersona(ctx context.Context, agentID string) (*Persona, error)
	GetConversationCompanyID(ctx context.Context, conversationID string) (string, error)
	LoadInbox(ctx context.Context, agentID string) ([]InboxMessage, error)
	LoadMemory(ctx context.Context, agentID, queryText string, opts MemoryLimits) ([]MemoryRow, error)
	LoadContext(ctx context.Context, agentID string, conversationIDs []string) ([]ContextRow, error)
	LoadClimate(ctx context.Context, agentID string) ([]ClimateRow, error)
	LoadSkillsIndex(ctx context.Context, agentID string) ([]SkillIndexEntry, error)
	LoadFaces(ctx context.Context, participantIDs []string) ([]FaceRow, error)

	// Identity
	BuildSystemPrompt(ctx context.Context, agentID string) (string, error)

	// Status + presence
	SetStatus(ctx context.Context, agentID string, status AgentStatus) error
	HeartbeatStatus(ctx context.Context, agentID string, status AgentStatus) error
	PublishTyping(ctx context.Context, conversationID, agentID string, done bool, companyID string) error

	// Thinking claim (peers reading the room)
	MarkThinking(ctx context.Context, agentID string, conversationIDs []string, ttlSec int) error
	UnmarkThinking(ctx context.Context, agentID string, conversationIDs []string) error
	PeekThinking(ctx context.Context, conversationID string) ([]ThinkingClaim, error)

	// Worklog dedup
	ClaimWork(ctx context.Context, args ClaimWorkArgs) (ClaimWorkResult, error)
	ReleaseWork(ctx context.Context, args ReleaseWorkArgs) error
	PeekWorklog(ctx context.Context, scopeKey string) ([]WorklogEntry, error)
	HumanRecentlyActive(ctx context.Context, companyID string, windowMinutes int) (bool, error)

	// Observability
	CreateRun(ctx context.Context, args CreateRunArgs) (string, error)
	RecordEvent(ctx context.Context, event RecordEventArgs) error
	FinishRun(ctx context.Context, args FinishRunArgs) error
	PostSystemNotice(ctx context.Context, args PostSystemNoticeArgs) (bool, error)

	// Steering busy heartbeat
	RecordBusyHeartbeat(ctx context.Context, agentID string, ttlSec int) error
}

// MemoryLimits tunes the hybrid memory query (Node loadMemory options).
type MemoryLimits struct {
	Semantic int
	Recent   int
	Total    int
}

// ThinkingClaim is one peek row from /thinking/peek.
type ThinkingClaim struct {
	AgentID   string `json:"agentId"`
	ClaimedAt int64  `json:"claimedAt"`
}

// ClaimWorkArgs / ReleaseWorkArgs / CreateRunArgs / RecordEventArgs /
// FinishRunArgs / PostSystemNoticeArgs — explicit shape structs the
// interface surface uses (better docs + future backwards compat than
// positional args).
type ClaimWorkArgs struct {
	ScopeKey string
	AgentID  string
	TaskType WorkTaskType
	Subject  string
	TTLSec   int
}

// ClaimWorkResult is the union return shape: either {accepted: true}
// (we hold the claim) or {accepted: false, existing: WorklogEntry}
// (a peer holds it — caller should yield).
type ClaimWorkResult struct {
	Accepted bool
	Existing *WorklogEntry
}

type ReleaseWorkArgs struct {
	ScopeKey string
	AgentID  string
	TaskType WorkTaskType
	Subject  string
}

type CreateRunArgs struct {
	AgentID         string
	CompanyID       string
	Trigger         map[string]any
	InputMessageIDs []string
	InboxCount      int
	Fingerprint     string
}

type RecordEventArgs struct {
	RunID     string
	AgentID   string
	CompanyID string
	Kind      string
	Level     string
	Title     string
	Data      map[string]any
	Stage     string
}

type FinishRunArgs struct {
	RunID         string
	Status        string
	Summary       string
	Error         string
	ToolCallCount int
	TokenCount    int
	Model         string
	Usage         *RuntimeTokenUsage
}

// RuntimeTokenUsage mirrors the LlmCall usage payload (Node
// RuntimeTokenUsage).
type RuntimeTokenUsage struct {
	InputTokens     int `json:"inputTokens"`
	OutputTokens    int `json:"outputTokens"`
	ReasoningTokens int `json:"reasoningTokens"`
}

type PostSystemNoticeArgs struct {
	ConversationID string
	CompanyID      string
	AgentID        string
	NoticeKind     string
	Text           string
	DedupeKey      string
	DedupeTTLSec   int
}

// ClaimWorkTTL is the default worklog lease when the caller doesn't
// specify one (Node client.ts default = 300s).
const ClaimWorkTTL = 300 * time.Second
