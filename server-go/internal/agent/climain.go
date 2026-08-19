// cumora CLI — unified command dispatch (cli.ts cmd* parity, minimal
// cloud-side surface). Every subcommand renders the same text/exit-code
// contract the Node CLI produces so the agent prompt behavior is
// identical. The full 6000-line cli.ts surface is a documented P0 gap;
// each command here is a faithful port of its Node sibling.
package agent

import (
	"context"
	"fmt"
	"strings"
)

// CliEnv carries what every command needs.
type CliEnv struct {
	Store     *Store
	Redis     RedisAccess
	AgentID   string
	CompanyID string
	// Sink delivers wake events from card/kanban mutations (nil-safe).
	Sink WakeSink
	// Logger streams command lines (nil-safe).
	Logger func(format string, args ...any)
}

// CliResult is the command outcome (exit code 1 = error, 2 = HELD).
type CliResult struct {
	Text     string `json:"text"`
	ExitCode int    `json:"exitCode"`
	Ok       bool   `json:"ok"`
}

// RunCLI parses argv (leading --as <id> handled by the caller) and
// dispatches the subcommand. Commands return the rendered text the
// agent sees.
func RunCLI(ctx context.Context, env *CliEnv, argv []string) (CliResult, error) {
	if len(argv) == 0 {
		return CliResult{Text: "usage: cumora <command> [args]", ExitCode: 1}, nil
	}
	cmd := argv[0]
	args := argv[1:]
	log := func(format string, a ...any) {
		if env.Logger != nil {
			env.Logger(format, a...)
		}
	}
	switch cmd {
	case "reply":
		return cliReply(ctx, env, args)
	case "inbox":
		text, err := Inbox(ctx, env.Store, env.AgentID, first(args), false)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return CliResult{Text: text, ExitCode: 0, Ok: true}, nil
	case "status":
		text, err := Status(ctx, env.Store, env.AgentID, false)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return CliResult{Text: text, ExitCode: 0, Ok: true}, nil
	case "glance":
		text, err := Glance(ctx, env.Store, env.Redis, env.AgentID, first(args), false)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return CliResult{Text: text, ExitCode: 0, Ok: true}, nil
	case "memory":
		about := flagValue(args, "--about")
		kind := flagValue(args, "--kind")
		limit := 20
		if n := flagInt(args, "--limit"); n > 0 {
			limit = n
		}
		text, err := Memory(ctx, env.Store, env.AgentID, about, kind, limit, false)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return CliResult{Text: text, ExitCode: 0, Ok: true}, nil
	case "docs":
		text, err := Doc(ctx, env.Store, env.CompanyID, false)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return CliResult{Text: text, ExitCode: 0, Ok: true}, nil
	case "doc":
		return cliDoc(ctx, env, args)
	case "kanban":
		op, arg := first(args), second(args)
		text, err := Kanban(ctx, env.Store, env.Redis, env.AgentID, env.CompanyID, op, arg, false)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return CliResult{Text: text, ExitCode: 0, Ok: true}, nil
	case "card":
		op, arg1, arg2 := first(args), second(args), third(args)
		text, err := Card(ctx, env.Store, env.Redis, env.Sink, env.AgentID, env.CompanyID, op, arg1, arg2, false)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return CliResult{Text: text, ExitCode: 0, Ok: true}, nil
	case "calendar":
		all := hasFlag(args, "--all")
		status := flagValue(args, "--status")
		text, err := Calendar(ctx, env.Store, env.CompanyID, env.AgentID, all, status, false)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return CliResult{Text: text, ExitCode: 0, Ok: true}, nil
	case "dm":
		return cliDM(ctx, env, args)
	case "skills":
		text, err := SkillList(ctx, env.Store, env.AgentID, false)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return CliResult{Text: text, ExitCode: 0, Ok: true}, nil
	case "workspace":
		return cliWorkspace(ctx, env, args)
	case "poll":
		return cliPoll(ctx, env, args)
	default:
		log("unknown cumora subcommand %q", cmd)
		return CliResult{Text: fmt.Sprintf("unknown cumora subcommand %q", cmd), ExitCode: 1}, nil
	}
}

func cliReply(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	if len(args) < 2 {
		return CliResult{Text: "reply <conversationId> <body>", ExitCode: 1}, nil
	}
	convoID := args[0]
	// --file <path> reads the body from the agent workspace.
	body := strings.Join(args[1:], " ")
	if f := flagValue(args, "--file"); f != "" {
		b, err := env.Store.WorkspaceRead(ctx, env.AgentID, f)
		if err != nil {
			return CliResult{Text: "read file: " + err.Error(), ExitCode: 1}, nil
		}
		body = b
	}
	flags := ReplyFlags{}
	for _, a := range args {
		switch a {
		case "--send-anyway":
			flags.SendAnyway = true
		case "--continue", "--also":
			flags.Continue = true
		}
	}
	res, err := Reply(ctx, env.Store, env.Redis, env.AgentID, convoID, body, flags)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	if res.ExitCode != 0 {
		return CliResult{Text: res.HeldReason, ExitCode: res.ExitCode}, nil
	}
	return CliResult{Text: fmt.Sprintf("posted (seq=%d)", res.Seq), ExitCode: 0, Ok: true}, nil
}

func cliDoc(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	if len(args) == 0 {
		return CliResult{Text: "doc create <title> <body> | doc ls", ExitCode: 1}, nil
	}
	switch args[0] {
	case "create":
		if len(args) < 3 {
			return CliResult{Text: "doc create <title> <body>", ExitCode: 1}, nil
		}
		title := args[1]
		body := strings.Join(args[2:], " ")
		force := hasFlag(args, "--force")
		res, err := DocCreate(ctx, env.Store, env.Redis, env.AgentID, env.CompanyID, title, body, force)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		if res.Held {
			return CliResult{Text: res.Reason, ExitCode: 2}, nil
		}
		return CliResult{Text: "created " + res.DocID, ExitCode: 0, Ok: true}, nil
	default:
		text, err := Doc(ctx, env.Store, env.CompanyID, false)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return CliResult{Text: text, ExitCode: 0, Ok: true}, nil
	}
}

func cliDM(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	if len(args) < 2 {
		return CliResult{Text: "dm <partnerId> <opening>", ExitCode: 1}, nil
	}
	partner := args[0]
	opening := strings.Join(args[1:], " ")
	res, err := DM(ctx, env.Store, env.Redis, env.AgentID, partner, "", opening)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	return CliResult{Text: "posted to " + res.ConversationID, ExitCode: 0, Ok: true}, nil
}

func cliPoll(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	if len(args) == 0 {
		return CliResult{Text: "poll create <convoId> <question> --options a,b,c | poll vote <messageId> <option> | poll close <messageId>", ExitCode: 1}, nil
	}
	switch args[0] {
	case "create":
		if len(args) < 3 {
			return CliResult{Text: "poll create <convoId> <question> --options a,b,c", ExitCode: 1}, nil
		}
		convoID := args[1]
		question := args[2]
		opts := strings.Split(flagValue(args, "--options"), ",")
		if len(opts) == 0 || (len(opts) == 1 && opts[0] == "") {
			return CliResult{Text: "--options required (comma-separated)", ExitCode: 1}, nil
		}
		mode := flagValue(args, "--mode")
		if mode != "single" && mode != "multi" {
			mode = "single"
		}
		messageID, seq, _, err := env.Store.PollCreate(ctx, env.Redis, convoID, env.CompanyID, env.AgentID, question, mode, opts, nil)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return CliResult{Text: fmt.Sprintf("poll posted (%s, seq=%d)", messageID, seq), ExitCode: 0, Ok: true}, nil
	case "vote":
		if len(args) < 3 {
			return CliResult{Text: "poll vote <messageId> <option>", ExitCode: 1}, nil
		}
		opt := args[2]
		if err := env.Store.PollVote(ctx, env.Redis, env.CompanyID, args[1], env.AgentID, "agent", []string{opt}); err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return CliResult{Text: "voted", ExitCode: 0, Ok: true}, nil
	case "close":
		if len(args) < 2 {
			return CliResult{Text: "poll close <messageId>", ExitCode: 1}, nil
		}
		if err := env.Store.PollClose(ctx, env.Redis, env.CompanyID, args[1], env.AgentID); err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return CliResult{Text: "poll closed", ExitCode: 0, Ok: true}, nil
	default:
		return CliResult{Text: "unknown poll subcommand " + args[0], ExitCode: 1}, nil
	}
}

// --- workspace (agent virtual FS, cli.ts cmdWorkspace parity) ----------

func cliWorkspace(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	if len(args) == 0 {
		return CliResult{Text: "workspace ls [<dir>] | workspace cat <path> | workspace write <path> <body> | workspace rm <path>", ExitCode: 1}, nil
	}
	switch args[0] {
	case "ls":
		prefix := first(args[1:])
		rows, err := env.Store.WorkspaceList(ctx, env.AgentID, prefix)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		var b strings.Builder
		for _, r := range rows {
			fmt.Fprintf(&b, "%s\n", r.Path)
		}
		if b.Len() == 0 {
			b.WriteString("(empty workspace)")
		}
		return CliResult{Text: b.String(), ExitCode: 0, Ok: true}, nil
	case "cat":
		if len(args) < 2 {
			return CliResult{Text: "workspace cat <path>", ExitCode: 1}, nil
		}
		body, err := env.Store.WorkspaceRead(ctx, env.AgentID, args[1])
		if err != nil {
			return CliResult{Text: "no such file: " + args[1], ExitCode: 1}, nil
		}
		return CliResult{Text: body, ExitCode: 0, Ok: true}, nil
	case "write":
		if len(args) < 3 {
			return CliResult{Text: "workspace write <path> <body>", ExitCode: 1}, nil
		}
		if err := env.Store.WorkspaceWrite(ctx, env.AgentID, args[1], strings.Join(args[2:], " "), env.CompanyID); err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return CliResult{Text: "wrote " + args[1], ExitCode: 0, Ok: true}, nil
	case "rm":
		if len(args) < 2 {
			return CliResult{Text: "workspace rm <path>", ExitCode: 1}, nil
		}
		if err := env.Store.WorkspaceDelete(ctx, env.AgentID, args[1]); err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return CliResult{Text: "removed " + args[1], ExitCode: 0, Ok: true}, nil
	default:
		return CliResult{Text: "unknown workspace subcommand " + args[0], ExitCode: 1}, nil
	}
}

func first(a []string) string {
	if len(a) == 0 {
		return ""
	}
	return a[0]
}
func second(a []string) string {
	if len(a) < 2 {
		return ""
	}
	return a[1]
}
func third(a []string) string {
	if len(a) < 3 {
		return ""
	}
	return a[2]
}
func hasFlag(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}
func flagValue(args []string, flag string) string {
	for i := 0; i < len(args)-1; i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}
func flagInt(args []string, flag string) int {
	v := flagValue(args, flag)
	if v == "" {
		return 0
	}
	n := 0
	for _, c := range v {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int(c-'0')
	}
	return n
}
