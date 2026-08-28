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

// VerifierTimeout caps one completion-verification call
// (turn.ts VERIFIER_TIMEOUT_MS = 10s).
const VerifierTimeout = 10 * time.Second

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
	Store        *Store
	Ledger       *Ledger
	Redis        RedisAccess
	Model        TurnModel
	Verifier     VerifierModel
	Fingerprints *Fingerprints
	Steer        *SteerHub
	Tools        map[string]ToolFunc
	// SystemPrompt loads the request-time persona/workspace prompt.
	// Nil keeps the compact test/model-only path.
	SystemPrompt    func(context.Context, string) (string, error)
	OnStreamDelta   func(delta string)
	CompactionModel string
	VerifierModel   string
	Summarizer      func(ctx context.Context, dropped []string) (string, error)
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
	inbox, err := tr.Store.LoadAgentInbox(ctx, agentID)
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
	history := renderInboxRows(inbox)
	if tr.SystemPrompt != nil {
		if prompt, promptErr := tr.SystemPrompt(ctx, agentID); promptErr == nil && strings.TrimSpace(prompt) != "" {
			history = append([]string{"[system]\n" + prompt}, history...)
		}
	}
	var declared *TurnStatusOutput
	sideEffects := []string{}
	hops := 0
	// Auto-relay tracking (turn.ts parity): plain assistant text that the
	// model declared should be relayed via assistantTextAction='reply'.
	pendingAssistantText := ""
	postedReplyViaTool := false

	for hop := 0; hop < MaxHops; hop++ {
		hops = hop + 1
		t0 := time.Now()

		// Mid-turn steering drain (steer.ts parity): any queued steer
		// messages from the bus fold into the NEXT model input so the
		// agent answers the direct ping without a separate wake. Drained
		// at hop start (debounce + per-turn budgets inside the queue).
		if tr.Steer != nil {
			if q := tr.Steer.Queue(agentID); q.CanDrain(time.Now()) {
				batch := q.Drain()
				for _, item := range batch {
					sideEffects = append(sideEffects, "steer:"+item.MessageID)
				}
				history = append(history, tr.renderSteerBatch(batch)...)
				q.ResetTurn()
			}
		}

		// Auto-compaction (turn-compaction.ts parity): when the
		// transcript crosses the model's soft threshold (75% of its
		// context window), shrink it before the next hop — stage 1
		// trims oversized tool outputs, stage 2 drops the oldest tool
		// exchanges, and a wired Summarizer upgrades the drop into an
		// LLM-summarized splice.
		if tr.CompactionModel != "" {
			budget := CompactThresholdFor(tr.CompactionModel)
			stillOver := func(tokens int) bool { return tokens > budget }
			var cr *CompactionResult
			if tr.Summarizer != nil {
				cr = CompactHistoryWithSummary(history, stillOver, func(dropped []string) (string, error) { return tr.Summarizer(ctx, dropped) })
			} else {
				cr = CompactHistory(history, stillOver)
			}
			if cr.TruncatedOutputCount > 0 || cr.DroppedPairCount > 0 {
				history = cr.Lines
				tr.recordHop(ctx, agentID, companyID, runID, convoID, hop+1, "compacted", "", time.Since(t0))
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
				if tc.Name == "reply" || tc.Name == "dm_with" {
					postedReplyViaTool = true // model already delivered its text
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
			if name == "reply" || name == "dm_with" {
				postedReplyViaTool = true
			}
			continue
		}

		// Plain text: append and end (a terminal turn-status declaration
		// may still be present from a prior hop).
		history = append(history, reply)
		if strings.TrimSpace(reply) != "" {
			pendingAssistantText = reply
		}
		break
	}

	out := &TurnOutcome{Status: "completed", RunID: runID, Hops: hops}
	if declared != nil {
		out.Declared = declared.Status
	}

	// Semantic completion verification when a terminal status was
	// declared (silence ≠ done). Gating (turn.ts shouldVerifyTerminal
	// Completion): inbox non-empty + terminal status + the reply was NOT
	// already posted via a reply tool + at least one side effect. Runs
	// under a 10s timeout (VERIFIER_TIMEOUT_MS); timeout/error = pass.

	if declared != nil && tr.Verifier != nil && IsTerminalTurnStatus(declared.Status) &&
		len(inbox) > 0 && !postedReplyViaTool && len(sideEffects) > 0 {
		statusJSON, _ := json.Marshal(declared)
		prompt := BuildVerifierPrompt(strings.Join(history, "\n"), string(statusJSON), sideEffects)
		vctx, vcancel := context.WithTimeout(ctx, VerifierTimeout)
		raw, verr := tr.Verifier.GenerateJSON(vctx, prompt)
		vcancel()
		_ = EnforceModelPolicy(tr.VerifierModel, PurposeCompletionVerify)
		if verr == nil {
			if verdict, ok := ParseCompletionVerification(raw); ok && !verdict.Complete {
				out.Status = "completed"
				out.Summary = "completion rejected: " + verdict.Reason
			}
		}
	}

	// Auto-relay (turn.ts + auto-relay.ts parity): plain assistant text
	// is not visible in Cumora; when the model declared
	// assistantTextAction='reply' targeting one of the conversations that
	// woke this turn — and did NOT already post via a reply tool — relay
	// the text there. A rejected target fails the turn loudly.
	if pendingAssistantText != "" && !postedReplyViaTool && declared != nil &&
		declared.AssistantTextAction == "reply" && declared.ReplyConversationID != "" {
		// The wake inbox belongs to convoID; the declared target must be
		// one of the conversations that woke this turn (auto-relay.ts:
		// "the runtime just checks that the target is in the woke set").
		targetOK := declared.ReplyConversationID == convoID
		if !targetOK {
			return &TurnOutcome{
				Status: "failed", RunID: runID, Hops: hops,
				Summary: "Rejected declared assistant-text relay target",
			}, nil
		}
		if _, err := tr.Store.SendMessage(ctx, declared.ReplyConversationID, agentID, pendingAssistantText); err != nil {
			return &TurnOutcome{
				Status: "failed", RunID: runID, Hops: hops,
				Summary: fmt.Sprintf("Auto-relay reply failed: %v", err),
			}, nil
		}
		tr.recordHop(ctx, agentID, companyID, runID, convoID, hops+1, "auto_relay", "", 0)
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

// renderSteerBatch splices a drained steer batch into the hop history:
// batches at or under SteerSummarizeThreshold go in VERBATIM (each item
// tagged with its conversation so replies land in the right room);
// larger batches are condensed via the Summarizer when wired (10s
// timeout), falling back to verbatim on error — turn.ts
// renderSteerBatchVerbatim / summarizeSteerBatch parity.
func (tr *TurnRunner) renderSteerBatch(batch []SteerItem) []string {
	if len(batch) == 0 {
		return nil
	}
	tagged := func(s SteerItem) string {
		author := s.AuthorName
		if author == "" {
			author = "user"
		}
		convo := s.ConversationID
		if convo == "" {
			convo = "(unknown conversation)"
		}
		body := s.Body
		if len(body) > 400 {
			body = body[:400]
		}
		return fmt.Sprintf("@%s (in conversation %s):\n%s", author, convo, body)
	}
	header := fmt.Sprintf("[Mid-turn update — %d new messages received while you were working]", len(batch))
	tail := "Re-assess your current plan in light of these and continue. CRITICAL — each new message above is tagged \"(in conversation <id>)\". When you reply, use `cumora reply <that exact id> ...` so the response lands in the conversation it came FROM."

	if len(batch) <= SteerSummarizeThreshold || tr.Summarizer == nil {
		lines := []string{header, ""}
		for _, s := range batch {
			lines = append(lines, tagged(s), "")
		}
		lines = append(lines, tail)
		return lines
	}

	flat := make([]string, 0, len(batch))
	for _, s := range batch {
		flat = append(flat, tagged(s))
	}
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	summary, err := tr.Summarizer(sctx, flat)
	if err != nil || strings.TrimSpace(summary) == "" {
		// Summarizer failed → verbatim fallback.
		lines := []string{header, ""}
		for _, s := range batch {
			lines = append(lines, tagged(s), "")
		}
		lines = append(lines, tail)
		return lines
	}
	return []string{
		fmt.Sprintf("[Mid-turn update — %d new messages received while you were working; summarized]", len(batch)),
		"",
		summary,
		"",
		tail,
	}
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

func renderInboxRows(inbox []InboxRow) []string {
	out := make([]string, 0, len(inbox))
	for _, m := range inbox {
		name := m.AuthorName
		if name == "" {
			name = m.AuthorID
		}
		line := fmt.Sprintf("[%s] %s: %s", m.ConversationTitle, name, truncate(m.Body, 400))
		if m.ConversationTopic != nil && *m.ConversationTopic != "" {
			line += "\nTopic: " + *m.ConversationTopic
		}
		if m.Quoted != nil {
			line += fmt.Sprintf("\n↳ %s: %s", m.Quoted.AuthorName, truncate(m.Quoted.Body, 240))
		}
		out = append(out, line)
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
