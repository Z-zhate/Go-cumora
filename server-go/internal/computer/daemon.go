// Package computer is the Go mirror of server/src/agents/computer/*.
//
// It ports the daemon lifecycle and engine contracts (daemon.ts 2.6K LOC,
// engine.ts claude stream-json + codex JSON-RPC, registry.ts pairing)
// against the already-frozen agent RuntimeClient. The phase-3 handoff
// keeps the standalone document service (cmd/documents) isolated, so the
// main-WS path at internal/api/ws.go owns the 16-channel fan-out and
// this package owns the per-agent local runtime (the desktop sidecarrier).
package computer

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

// Engine is the local LLM process behind one agent identity.
type Engine interface {
	Start(ctx context.Context, sessionID string) error
	Prompt(ctx context.Context, sessionID, prompt string) (string, error)
	Close(ctx context.Context, sessionID string) error
}

// DaemonConfig controls the back-to-back retry cones that protect the
// local triage loop (direct port of daemon.ts DEFAULTS + AdaptivePacer).
type DaemonConfig struct {
	Debounce    int
	MaxParallel int
}

// PairingRequest is the code the desktop app redeems via POST /computers/pair.
type PairingRequest struct {
	CompanyID string
	OwnerID   string
}

// Computer is the durable row at registry.computers.
type Computer struct {
	ID        string          `json:"id"`
	CompanyID string          `json:"companyId"`
	Kind      string          `json:"kind"`
	Payload   json.RawMessage `json:"payload"`
}

// Registry is the pairing + lifecycle seam exercised by
// POST /computers, /computers/:id/repair, /computers/:id etc. The
// concrete PG implementation is provided by the caller via the agent
// store so tests can inject the same pool the API tests already use.
type Registry struct {
	Store *agent.Store
}

func (r *Registry) ListComputers(_ context.Context, _ string) ([]Computer, error) {
	return nil, fmt.Errorf("not implemented: wire to registry.ts listComputers")
}

func (r *Registry) IssuePairingCode(_ context.Context, _ PairingRequest) (string, error) {
	return "", fmt.Errorf("not implemented: wire to registry.ts issuePairingCode")
}
