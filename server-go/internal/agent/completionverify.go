// Turn-completion verification (turn.ts verifyTerminalCompletion
// parity): after the model declares a terminal status, a small-model
// verifier checks the turn may actually end — a reaction is only a
// valid lightweight response when no deliverable is still missing.
// Silence ≠ done: the verdict gates the loop's exit.
package agent

import (
	"context"
	"encoding/json"
	"strings"
)

// CompletionVerification is the verifier's JSON verdict.
type CompletionVerification struct {
	Complete bool   `json:"complete"`
	Reason   string `json:"reason"`
	NextStep string `json:"next_step"`
}

// VerifierInstructions is the fixed verifier prompt (turn.ts).
const VerifierInstructions = `You are Cumora's turn-completion verifier. Decide whether agent completion may safely end this turn.

Use semantic judgment, not keyword rules. Read the actual conversation and the actual side effects. A reaction can be a valid lightweight response only when the human did not ask for a deliverable, answer, artifact, image, file, external action, or status report that remains missing. If the human asked for work and the side effects only acknowledge it, completion is false.

Do not require this specific agent to repeat work already genuinely completed by another teammate in the visible context. Do require continuation when nobody has delivered the requested result or a clear user-visible failure/clarifying question.

Reply ONLY as JSON: {"complete":boolean,"reason":"short factual reason","next_step":"what the agent should do next if incomplete, otherwise empty"}.`

// VerifierContextLimit mirrors the 24k context slice.
const VerifierContextLimit = 24_000

// ParseCompletionVerification extracts the verdict JSON with tolerance
// for model preamble (extractJsonObject semantics): finds the first
// {...} block, requires a boolean complete. reason/next_step fall back
// to defaults like the Node parser.
func ParseCompletionVerification(raw string) (*CompletionVerification, bool) {
	obj := extractJSONObject(raw)
	if obj == nil {
		return nil, false
	}
	var v struct {
		Complete   any `json:"complete"`
		Reason     any `json:"reason"`
		NextStep   any `json:"next_step"`
		NextStep2  any `json:"nextStep"`
	}
	if err := json.Unmarshal(obj, &v); err != nil {
		return nil, false
	}
	complete, ok := v.Complete.(bool)
	if !ok {
		return nil, false
	}
	reason, _ := v.Reason.(string)
	reason = strings.TrimSpace(reason)
	if len(reason) > 800 {
		reason = reason[:800]
	}
	if reason == "" {
		if complete {
			reason = "completion accepted"
		} else {
			reason = "completion rejected"
		}
	}
	next, _ := v.NextStep.(string)
	if next == "" {
		next, _ = v.NextStep2.(string)
	}
	next = strings.TrimSpace(next)
	if len(next) > 800 {
		next = next[:800]
	}
	return &CompletionVerification{Complete: complete, Reason: reason, NextStep: next}, true
}

// extractJSONObject finds the first balanced {...} object in the text
// (JSON may be wrapped in prose or code fences).
func extractJSONObject(s string) []byte {
	start := strings.IndexByte(s, '{')
	if start < 0 {
		return nil
	}
	depth := 0
	inString := false
	escaped := false
	for i := start; i < len(s); i++ {
		c := s[i]
		switch {
		case inString:
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
		case c == '"':
			inString = true
		case c == '{':
			depth++
		case c == '}':
			depth--
			if depth == 0 {
				return []byte(s[start : i+1])
			}
		}
	}
	return nil
}

// VerifierSideEffects renders the last 20 side effects for the prompt.
func VerifierSideEffects(effects []string) string {
	if len(effects) == 0 {
		return "(none)"
	}
	if len(effects) > 20 {
		effects = effects[len(effects)-20:]
	}
	b, err := json.MarshalIndent(effects, "", "  ")
	if err != nil {
		return "(none)"
	}
	return string(b)
}

// BuildVerifierPrompt assembles the verifier input (context slice +
// declared status + side effects).
func BuildVerifierPrompt(renderedContext string, turnStatusJSON string, sideEffects []string) string {
	if len(renderedContext) > VerifierContextLimit {
		renderedContext = renderedContext[:VerifierContextLimit]
	}
	return strings.Join([]string{
		"Conversation context visible to the agent:",
		renderedContext,
		"",
		"Agent terminal status declaration:",
		turnStatusJSON,
		"",
		"World side effects produced during this turn:",
		VerifierSideEffects(sideEffects),
		"",
		"May the runtime accept this terminal status, or must the same agent continue the turn?",
	}, "\n")
}

// VerifierModel is the injectable small-model surface (the eino
// ResponsesModel satisfies it at assembly time).
type VerifierModel interface {
	// GenerateJSON returns the model's raw text for the prompt (the
	// verdict JSON is parsed by ParseCompletionVerification).
	GenerateJSON(ctx context.Context, prompt string) (string, error)
}
