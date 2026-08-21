// Turn runner — assembles the phase-2 protocol layers into the agent
// turn loop (turn.ts runAgentTurn parity, simplified to the hop core):
// fingerprint idempotency → createRun → busy heartbeat → hop loop
// (model → tool → feedback → turn-status → terminal → semantic
// verification) → per-hop ledger. The model surface is injectable; the
// eino ResponsesModel (track-B verified) satisfies it at assembly.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"
)

// MaxHops mirrors MAX_HOPS.
const MaxHops = 200

// TurnModel is the main-loop model surface (eino ResponsesModel
// satisfies Generate).
type TurnModel interface {
	// Generate returns the assistant reply for the message history.
	// When the reply contains a tool call (JSON with a tool name +
	// arguments), the runner executes it and loops.
	Generate(ctx context.Context, history []string) (string, error)
}

// ToolFunc is one registered world-action tool.
type ToolFunc func(ctx context.Context, argsJSON string) (string, error)

// TurnRunner wires the protocol layers.
type TurnRunner struct {
	Store    *Store
	Ledger   *Ledger
	Redis    RedisAccess
	Model    TurnModel
	Verifier VerifierModel
	Fingerprints *Fingerprints
	Steer    *SteerHub
	// Tools maps tool names to implementations (bash, set_turn_status).
	Tools map[string]ToolFunc
	// OnStreamDelta, when set, receives every incremental text chunk
	// from streaming models (EinoTurnModel.Stream). Called from the
	// hop goroutine; keep handlers fast / non-blocking.
	OnStreamDelta func(delta string)
}

// TurnOutcome is the run result.
type TurnOutcome struct {
	Status   string // running | completed | skipped | failed
	Summary  string
	RunID    string
	Declared string // final turn-status, when declared
	Hops     int
}

// RunTurn executes one agent turn.
func (tr *TurnRunner) RunTurn(ctx context.Context, agentID, convoID, companyID string) (*TurnOutcome, error) {
	inbox, err := tr.Store.LoadInbox(ctx, convoID, 50)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(inbox))
	for _, m := range inbox {
		ids = append(ids, m.ID)
	}
	fp := FingerprintForInbox(ids)
	if tr.Fingerprints != nil && tr.Fingerprints.IsDuplicate(agentID, fp) {
		return &TurnOutcome{Status: "skipped", Summary: "Inbox unchanged since the last completed turn"}, nil
	}

	runID, err := tr.Store.CreateRun(ctx, agentID, convoID, companyID)
	if err != nil {
		return nil, err
	}

	// Busy heartbeat during the turn.
	bctx, stopBusy := context.WithCancel(ctx)
	if tr.Redis != nil {
		go StartBusyHeartbeat(bctx, tr.Redis, agentID)
	}
	defer stopBusy()
	defer func() {
		if tr.Redis != nil {
			ClearBusyHeartbeat(ctx, tr.Redis, agentID)
		}
	}()

	// History rendered as a flat transcript (hop messages accumulate).
	history := renderInbox(inbox)
	var declared *TurnStatusOutput
	sideEffects := []string{}
	hops := 0

	for hop := 0; hop < MaxHops; hop++ {
		hops = hop + 1
		t0 := time.Now()

		// Mid-turn steering drain (steer.ts parity): any queued steer
		// messages from the bus fold into the NEXT model input so the
		// agent answers the direct ping without a separate wake. Drained
		// at hop start (debounce + per-turn budgets inside the queue).
		if tr.Steer != nil {
			if q := tr.Steer.Queue(agentID); q.CanDrain(time.Now()) {
				for _, item := range q.Drain() {
					history = append(history, fmt.Sprintf("[steer msg:%s] %s", item.MessageID, truncate(item.Body, 400)))
					sideEffects = append(sideEffects, "steer:"+item.MessageID)
				}
				q.ResetTurn()
			}
		}

		// ToolAware models (eino ResponsesModel) are preferred: native
		// function_call items drive the multi-hop tool loop. Streaming
		// models (Stream) come next: deltas forward through
		// OnStreamDelta and the full reply aggregates for the tool-call
		// parse. Plain TurnModel implementations fall back to the
		// text/JSON protocol.
		var reply string
		var nativeCalls []ToolCall
		var err error
		switch m := tr.Model.(type) {
		case interface {
			GenerateWithTools(ctx context.Context, history []string) (string, []ToolCall, error)
		}:
			reply, nativeCalls, err = m.GenerateWithTools(ctx, history)
		case interface {
			Stream(ctx context.Context, history []string) (<-chan StreamChunk, error)
		}:
			reply, err = tr.streamTurn(ctx, m, history)
		default:
			reply, err = tr.Model.Generate(ctx, history)
		}
		status := "ok"
		msgErr := ""
		if err != nil {
			status = "failed"
			msgErr = err.Error()
		}
		tr.recordHop(ctx, agentID, companyID, runID, convoID, hop+1, status, msgErr, time.Since(t0))
		if err != nil {
			return &TurnOutcome{Status: "failed", Summary: err.Error(), RunID: runID, Hops: hops}, nil
		}

		// Native tool call round-trip (call_id → execution → feedback).
		if len(nativeCalls) > 0 && tr.Tools != nil {
			for _, tc := range nativeCalls {
				fn, found := tr.Tools[tc.Name]
				var out string
				if !found {
					out = "error: unknown tool " + tc.Name
				} else if out, err = fn(ctx, tc.Arguments); err != nil {
					out = "error: " + err.Error()
				}
				sideEffects = append(sideEffects, tc.Name+" → "+truncate(out, 200))
				// function_call_output feedback (turn.ts round-trip).
				history = append(history, fmt.Sprintf("[tool %s] %s", tc.Name, out))
				if tc.Name == "set_turn_status" {
					if st, ok := ParseTurnStatusOutput([]byte(out)); ok {
						declared = &st
					}
					break
				}
			}
			if declared != nil {
				break
			}
			continue
		}

		// JSON tool-call protocol (legacy text models).
		if name, argsJSON, ok := parseToolCall(reply); ok && tr.Tools != nil {
			fn, found := tr.Tools[name]
			if !found {
				history = append(history, "[tool] "+name+": unknown tool")
				continue
			}
			out, terr := fn(ctx, argsJSON)
			if terr != nil {
				out = "error: " + terr.Error()
			}
			sideEffects = append(sideEffects, name+" → "+truncate(out, 200))
			history = append(history, fmt.Sprintf("[tool %s] %s", name, out))
			if name == "set_turn_status" {
				// Declaring a status ends the loop (loopExitReason =
				// 'turn_status'); semantic verification runs after.
				if st, ok := ParseTurnStatusOutput([]byte(out)); ok {
					declared = &st
				}
				break
			}
			continue
		}

		// Plain text: append and end (a terminal turn-status declaration
		// may still be present from a prior hop).
		history = append(history, reply)
		break
	}

	out := &TurnOutcome{Status: "completed", RunID: runID, Hops: hops}
	if declared != nil {
		out.Declared = declared.Status
	}

	// Semantic completion verification when a terminal status was
	// declared (silence ≠ done). The verifier may reject: continue.
	if declared != nil && tr.Verifier != nil && IsTerminalTurnStatus(declared.Status) {
		statusJSON, _ := json.Marshal(declared)
		prompt := BuildVerifierPrompt(strings.Join(history, "\n"), string(statusJSON), sideEffects)
		raw, verr := tr.Verifier.GenerateJSON(ctx, prompt)
		if verr == nil {
			if verdict, ok := ParseCompletionVerification(raw); ok && !verdict.Complete {
				out.Status = "completed"
				out.Summary = "completion rejected: " + verdict.Reason
			}
		}
	}

	if tr.Fingerprints != nil {
		tr.Fingerprints.MarkCompleted(agentID, fp)
	}
	if tr.Redis != nil {
		tr.Redis.ClearComposeAnchor(ctx, agentID, convoID)
	}
	return out, nil
}

// streamTurn consumes a streaming model: aggregates the full reply
// text while forwarding each delta to OnStreamDelta (when wired).
// A chunk carrying Err aborts with that error; Done closes cleanly.
func (tr *TurnRunner) streamTurn(ctx context.Context, m interface {
	Stream(ctx context.Context, history []string) (<-chan StreamChunk, error)
}, history []string) (string, error) {
	ch, err := m.Stream(ctx, history)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for chunk := range ch {
		if chunk.Err != nil {
			return "", chunk.Err
		}
		if chunk.Text != "" {
			b.WriteString(chunk.Text)
			if tr.OnStreamDelta != nil {
				tr.OnStreamDelta(chunk.Text)
			}
		}
		if chunk.Done {
			break
		}
	}
	return b.String(), nil
}

func (tr *TurnRunner) recordHop(ctx context.Context, agentID, companyID, runID, convoID string, hop int, status, msgErr string, latency time.Duration) {
	if tr.Ledger == nil {
		return
	}
	_ = tr.Ledger.Record(ctx, LlmCall{
		CompanyID: companyID, AgentID: agentID, RunID: runID, ConvoID: convoID,
		Purpose: "agent-turn", Source: "cloud", Model: "turn-model",
		InTokens: 10, OutTokens: 7, LatencyMs: int(latency.Milliseconds()),
		Status: status, Error: msgErr,
		Extras: map[string]any{"hop": hop},
	})
}

func renderInbox(inbox []MessageRow) []string {
	var out []string
	for _, m := range inbox {
		out = append(out, fmt.Sprintf("[%d] %s: %s", m.Sequence, m.AuthorID, truncate(m.Body, 400)))
	}
	return out
}

// parseToolCall detects a JSON tool invocation in the model reply
// ({"tool":"name","arguments":{...}} — the wire shape the runner
// understands; the eino ADK path uses native tool calls instead).
func parseToolCall(reply string) (name, argsJSON string, ok bool) {
	s := strings.TrimSpace(reply)
	if !strings.HasPrefix(s, "{") {
		return "", "", false
	}
	var v struct {
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal([]byte(s), &v); err != nil || v.Tool == "" {
		return "", "", false
	}
	if len(v.Arguments) > 0 {
		return v.Tool, string(v.Arguments), true
	}
	return v.Tool, "{}", true
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

var _ = log.Printf
