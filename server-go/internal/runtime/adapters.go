package runtime

import (
	"context"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

// Adapters bridging the runtime HTTP surface to the agent package's
// Store/Ledger (the inproc-client analogue).

type StoreAdapter struct {
	Store *agent.Store
}

var _ Store = (*StoreAdapter)(nil)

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

func (a *StoreAdapter) CreateRun(ctx context.Context, agentID, convoID, companyID string) (string, error) {
	return a.Store.CreateRun(ctx, agentID, convoID, companyID)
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
