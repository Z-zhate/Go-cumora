package agent

import "testing"

func TestParseTurnStatusOutput(t *testing.T) {
	cases := []struct {
		name   string
		raw    string
		ok     bool
		status string
	}{
		{"valid done", `{"status":"done","reason":"handled","next_step":"","assistant_text":"none"}`, true, "done"},
		{"camelCase fields", `{"status":"continue","reason":"more work","nextStep":"scan","assistantTextAction":"reply","replyConversationId":"c1"}`, true, "continue"},
		{"invalid status", `{"status":"pause"}`, false, ""},
		{"missing status", `{"reason":"x"}`, false, ""},
		{"non-object", `"done"`, false, ""},
		{"garbage", `{`, false, ""},
		{"waiting", `{"status":"waiting"}`, true, "waiting"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, ok := ParseTurnStatusOutput([]byte(c.raw))
			if ok != c.ok {
				t.Fatalf("ok = %v, want %v", ok, c.ok)
			}
			if ok && out.Status != c.status {
				t.Fatalf("status = %q, want %q", out.Status, c.status)
			}
		})
	}
}

func TestTurnStatusFieldCompatibility(t *testing.T) {
	// snake_case variant maps to the same fields as camelCase.
	out, ok := ParseTurnStatusOutput([]byte(
		`{"status":"blocked","reason":"api down","next_step":"retry","assistant_text":"drop","reply_conversation_id":"c9"}`))
	if !ok {
		t.Fatal("snake_case must parse")
	}
	if out.NextStep != "retry" || out.AssistantTextAction != "drop" || out.ReplyConversationID != "c9" {
		t.Fatalf("snake_case mapping: %+v", out)
	}
	// Unknown assistant_text falls back to none.
	out, _ = ParseTurnStatusOutput([]byte(`{"status":"done","assistant_text":"sideways"}`))
	if out.AssistantTextAction != "none" {
		t.Fatalf("fallback: %+v", out)
	}
}

func TestIsTerminalTurnStatus(t *testing.T) {
	if !IsTerminalTurnStatus("done") || !IsTerminalTurnStatus("waiting") {
		t.Fatal("done/waiting must be terminal")
	}
	for _, s := range []string{"continue", "needs_clarification", "blocked", ""} {
		if IsTerminalTurnStatus(s) {
			t.Fatalf("%q must not be terminal", s)
		}
	}
}
