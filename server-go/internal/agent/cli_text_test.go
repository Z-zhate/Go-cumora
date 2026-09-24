package agent

import (
	"strings"
	"testing"
)

// TestUnescapeChatParity pins the argv-body unescaping contract against the
// Node helper (server/src/agents/cli-parse.ts unescapeChat). An agent writing
// `cgpool reply <id> 'a\nb'` must get a real newline on BOTH runtimes — this
// was the "回得消息很多又有 \n" bug on the Go path.
func TestUnescapeChatParity(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"newline", `line1\nline2`, "line1\nline2"},
		{"double newline", `para1\n\npara2`, "para1\n\npara2"},
		{"tab and return", `a\tb\rc`, "a\tb\rc"},
		{"escaped backslash", `C:\\path`, `C:\path`},
		{"quotes", `he said \"hi\"`, `he said "hi"`},
		{"single quote", `it\'s`, `it's`},
		{"unknown escape survives", `regex \d+ and \w`, `regex \d+ and \w`},
		{"trailing backslash", `end\`, `end\`},
		{"no escapes is identity", `plain text`, `plain text`},
		{"CJK untouched", `你好\n世界`, "你好\n世界"},
		{"real newline kept", "already\nreal", "already\nreal"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := unescapeChat(tc.in); got != tc.want {
				t.Fatalf("unescapeChat(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestReplyBodyUnescapesInlineEscapes: the end-to-end path an agent actually
// takes — `reply <convo> 'a\nb'` must persist a real newline, not literal
// backslash-n. --file bodies stay verbatim (they never pass through a shell).
func TestReplyBodyUnescapesInlineEscapes(t *testing.T) {
	env, pool, ctx, convoID, _ := cliTestEnv(t)

	if res, err := RunCLI(ctx, env, []string{"reply", convoID, `第一段\n\n第二段`}); err != nil || res.ExitCode != 0 {
		t.Fatalf("reply: %+v %v", res, err)
	}
	var body string
	if err := pool.QueryRow(ctx, `
		SELECT body FROM messages
		 WHERE conversation_id=$1 AND author_id=$2 AND kind='text'
		 ORDER BY sequence DESC LIMIT 1`, convoID, env.AgentID).Scan(&body); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, "\n\n") {
		t.Fatalf("inline \\n not decoded; stored body = %q", body)
	}
	if strings.Contains(body, `\n`) {
		t.Fatalf("literal backslash-n survived into the message: %q", body)
	}

	// --file is verbatim: an escape written through a real file is the
	// author's literal intent, so it must NOT be decoded.
	if res, err := RunCLI(ctx, env, []string{"workspace", "write", "esc.md", `keep\nliteral`}); err != nil || res.ExitCode != 0 {
		t.Fatalf("workspace write: %+v %v", res, err)
	}
	if res, err := RunCLI(ctx, env, []string{"reply", convoID, "file body", "--file", "esc.md"}); err != nil || res.ExitCode != 0 {
		t.Fatalf("reply --file: %+v %v", res, err)
	}
	if err := pool.QueryRow(ctx, `
		SELECT body FROM messages
		 WHERE conversation_id=$1 AND author_id=$2 AND kind='text'
		 ORDER BY sequence DESC LIMIT 1`, convoID, env.AgentID).Scan(&body); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, `\n`) {
		t.Fatalf("--file body must stay verbatim, got %q", body)
	}
}
