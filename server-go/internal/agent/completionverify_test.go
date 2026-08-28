package agent

import (
	"strings"
	"testing"
)

func TestParseCompletionVerification(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		ok       bool
		complete bool
		reason   string
	}{
		{"plain json", `{"complete":true,"reason":"done","next_step":""}`, true, true, "done"},
		{"incomplete", `{"complete":false,"reason":"missing deliverable","next_step":"post the summary"}`, true, false, "missing deliverable"},
		{"camelCase nextStep", `{"complete":true,"nextStep":"x"}`, true, true, "completion accepted"},
		{"prose prefix", `Sure! Here: {"complete":false,"reason":"nope","next_step":"keep going"}`, true, false, "nope"},
		{"code fence", "```json\n{\"complete\":true,\"reason\":\"ok\"}\n```", true, true, "ok"},
		{"non-boolean complete", `{"complete":"yes"}`, false, false, ""},
		{"no json", `sorry, no verdict`, false, false, ""},
		{"unbalanced", `{"complete":true`, false, false, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v, ok := ParseCompletionVerification(c.raw)
			if ok != c.ok {
				t.Fatalf("ok = %v, want %v", ok, c.ok)
			}
			if ok {
				if v.Complete != c.complete || v.Reason != c.reason {
					t.Fatalf("verdict: %+v", v)
				}
			}
		})
	}
}

func TestBuildVerifierPrompt(t *testing.T) {
	ctx := strings.Repeat("c", 30_000) // over the 24k limit
	prompt := BuildVerifierPrompt(ctx, `{"status":"done"}`, []string{"replied to convo-1"})
	if !strings.Contains(prompt, "Conversation context visible") ||
		!strings.Contains(prompt, "May the runtime accept") {
		t.Fatalf("prompt shape: %q", prompt[:200])
	}
	if len(prompt) >= 30_000 {
		t.Fatalf("context not sliced to the limit: %d", len(prompt))
	}
	// Side effects render as JSON list.
	if !strings.Contains(prompt, `"replied to convo-1"`) {
		t.Fatalf("side effects missing: %q", prompt[len(prompt)-200:])
	}
	if VerifierSideEffects(nil) != "(none)" {
		t.Fatal("empty side effects render")
	}
}
