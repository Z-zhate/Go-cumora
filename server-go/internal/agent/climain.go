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

	"github.com/cuczhangyi/go-cumora/server-go/internal/document"
)

// CliEnv carries what every command needs.
type CliEnv struct {
	Store     *Store
	Redis     RedisAccess
	AgentID   string
	CompanyID string
	// DocRooms is the live document room manager for doc image edits
	// (nil → doc image/image-delete return a clear error).
	DocRooms *document.Manager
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
		op, arg1, arg2 := first(args), second(args), third(args)
		text, err := Kanban(ctx, env.Store, env.Redis, env.AgentID, env.CompanyID, op, arg1, arg2, false)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return CliResult{Text: text, ExitCode: 0, Ok: true}, nil
	case "card":
		op := first(args)
		if op == "add" || op == "create" {
			// card add <board_id> "<title>" --column <col_id> [--description ...] [--assign ...]
			return cliCardAdd(ctx, env, args)
		}
		arg1, arg2 := second(args), third(args)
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
	case "email":
		return cliEmail(ctx, env, args)
	case "contacts":
		return cliContacts(ctx, env, args)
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
	// Body = positional args only; every known flag + its value is
	// stripped (parseArgs parity — flags never leak into the message).
	body := strings.Join(stripReplyFlags(args[1:]), " ")
	if f := flagValue(args, "--file"); f != "" {
		b, err := env.Store.WorkspaceRead(ctx, env.AgentID, f)
		if err != nil {
			return CliResult{Text: "read file: " + err.Error(), ExitCode: 1}, nil
		}
		body = b
	}
	// Attachment in three local flavors (--generate-image is a
	// documented 503 — no image model on the Go tier yet):
	//   --attach <url> [--attach-name <name>]
	//   --attach-text <filename> <content>
	//   --attach-bytes <filename> --bytes-b64 <b64> [--bytes-mime <mime>]
	var attachment map[string]any
	switch {
	case flagValue(args, "--generate-image") != "":
		return CliResult{Text: "image generation not configured on this host", ExitCode: 1}, nil
	case flagValue(args, "--attach-text") != "":
		filename := flagValue(args, "--attach-text")
		content := flagValue(args, "--attach-text-content")
		if content == "" {
			content = body
			body = ""
		}
		if filename == "" || content == "" {
			return CliResult{Text: "--attach-text requires a filename and content", ExitCode: 1}, nil
		}
		attachment = map[string]any{"url": "", "name": filename, "kind": "file", "text": content}
	case flagValue(args, "--attach-bytes") != "":
		filename := flagValue(args, "--attach-bytes")
		b64 := flagValue(args, "--bytes-b64")
		if filename == "" || b64 == "" {
			return CliResult{Text: `--attach-bytes requires a filename and --bytes-b64 "<base64>"`, ExitCode: 1}, nil
		}
		att := map[string]any{"url": "", "name": filename, "kind": "file", "bytesB64": b64}
		if m := flagValue(args, "--bytes-mime"); m != "" {
			att["mime"] = strings.ToLower(m)
		}
		attachment = att
	case flagValue(args, "--attach") != "":
		url := flagValue(args, "--attach")
		name := flagValue(args, "--attach-name")
		if name == "" {
			parts := strings.Split(url, "/")
			name = parts[len(parts)-1]
			if name == "" {
				name = "attachment"
			}
		}
		attachment = map[string]any{"url": url, "name": name, "kind": "img"}
	}
	flags := ReplyFlags{}
	if q := flagValue(args, "--quote"); q != "" {
		flags.QuoteMessageID = q
	} else if q := flagValue(args, "-q"); q != "" {
		flags.QuoteMessageID = q
	}
	for _, a := range args {
		switch a {
		case "--send-anyway":
			flags.SendAnyway = true
		case "--continue", "--also":
			flags.Continue = true
		}
	}
	res, err := ReplyWithAttachment(ctx, env.Store, env.Redis, env.AgentID, convoID, body, flags, attachment)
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
		return CliResult{Text: "doc {ls|create|read|append|prepend|image|image-delete|replace|rename|delete} ...", ExitCode: 1}, nil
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
	case "image":
		// doc image <document_id> <url> [--alt "..."] [--at end|start |
		//   --replace "..." | --after "..." | --before "..."]
		if len(args) < 3 {
			return CliResult{Text: `usage: doc image <document_id> <url> [--alt "..."] [--at end|start | --replace "..." | --after "..." | --before "..."]`, ExitCode: 1}, nil
		}
		docID := args[1]
		src := args[2]
		if !strings.HasPrefix(src, "http://") && !strings.HasPrefix(src, "https://") {
			return CliResult{Text: "image url must be http(s)://", ExitCode: 1}, nil
		}
		alt := flagValue(args, "--alt")
		replaceAnchor := flagValue(args, "--replace")
		afterAnchor := flagValue(args, "--after")
		beforeAnchor := flagValue(args, "--before")
		atRaw := strings.ToLower(strings.TrimSpace(flagValue(args, "--at")))
		if atRaw == "" {
			atRaw = "end"
		}
		anchors := 0
		for _, a := range []string{replaceAnchor, afterAnchor, beforeAnchor} {
			if a != "" {
				anchors++
			}
		}
		if anchors > 1 {
			return CliResult{Text: fmt.Sprintf("pass only one of --replace / --after / --before (got %d)", anchors), ExitCode: 1}, nil
		}
		placement := document.ImagePlacement{Mode: atRaw}
		if anchors == 1 {
			switch {
			case replaceAnchor != "":
				placement = document.ImagePlacement{Mode: "replace", AnchorText: replaceAnchor}
			case afterAnchor != "":
				placement = document.ImagePlacement{Mode: "after", AnchorText: afterAnchor}
			default:
				placement = document.ImagePlacement{Mode: "before", AnchorText: beforeAnchor}
			}
		}
		// Tenant gate (document must exist in the caller's company).
		var docCompany string
		if err := env.Store.Pool.QueryRow(ctx, `SELECT company_id FROM documents WHERE id=$1 LIMIT 1`, docID).Scan(&docCompany); err != nil || docCompany != env.CompanyID {
			return CliResult{Text: fmt.Sprintf("document %s not found", docID), ExitCode: 1}, nil
		}
		res, err := env.DocRooms.ApplyAgentEdit(ctx, docID, env.AgentID, []document.AgentEditOp{{
			Kind: "image", Src: src, Alt: alt, Placement: placement,
		}})
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		// Anchor miss is a HARD error (rooms.ts parity: no end-of-doc
		// fallback — duplicate-image prevention).
		if placement.IsAnchored() && res.ImagePlaced == "anchor-missed" {
			snippet := placement.AnchorText
			if len(snippet) > 60 {
				snippet = snippet[:60]
			}
			return CliResult{Text: fmt.Sprintf("anchor not found in %s: %q. Re-read the doc and pick a snippet that uniquely identifies the target block — no image was inserted.", docID, snippet), ExitCode: 1}, nil
		}
		var where string
		if placement.IsAnchored() {
			a := placement.AnchorText
			if len(a) > 60 {
				a = a[:60]
			}
			where = fmt.Sprintf("%s block containing %q", placement.Mode, a)
		} else if placement.Mode == "start" {
			where = "at start"
		} else {
			where = "at end"
		}
		return CliResult{Text: fmt.Sprintf("inserted image into %s %s", docID, where), ExitCode: 0, Ok: true}, nil
	case "image-delete":
		// doc image-delete <document_id> [--src <url> | --src-contains <substr> | --alt <text>]
		if len(args) < 2 {
			return CliResult{Text: `usage: doc image-delete <document_id> [--src <exact_url> | --src-contains <substr> | --alt <text>]`, ExitCode: 1}, nil
		}
		docID := args[1]
		srcExact := flagValue(args, "--src")
		srcContains := flagValue(args, "--src-contains")
		altMatch := flagValue(args, "--alt")
		provided := 0
		for _, v := range []string{srcExact, srcContains, altMatch} {
			if v != "" {
				provided++
			}
		}
		if provided == 0 {
			return CliResult{Text: `usage: doc image-delete <document_id> [--src <exact_url> | --src-contains <substr> | --alt <text>]`, ExitCode: 1}, nil
		}
		if provided > 1 {
			return CliResult{Text: "pass only one of --src / --src-contains / --alt", ExitCode: 1}, nil
		}
		var docCompany string
		if err := env.Store.Pool.QueryRow(ctx, `SELECT company_id FROM documents WHERE id=$1 LIMIT 1`, docID).Scan(&docCompany); err != nil || docCompany != env.CompanyID {
			return CliResult{Text: fmt.Sprintf("document %s not found", docID), ExitCode: 1}, nil
		}
		match := document.ImageDeleteMatch{By: "alt", Alt: altMatch}
		if srcExact != "" {
			match = document.ImageDeleteMatch{By: "src", Src: srcExact}
		} else if srcContains != "" {
			match = document.ImageDeleteMatch{By: "src-contains", Substring: srcContains}
		}
		res, err := env.DocRooms.ApplyAgentEdit(ctx, docID, env.AgentID, []document.AgentEditOp{{
			Kind: "imageDelete", Match: match,
		}})
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		if res.ImagesDeleted == 0 {
			return CliResult{Text: fmt.Sprintf("no images in %s matched the criterion", docID), ExitCode: 1}, nil
		}
		plural := "s"
		if res.ImagesDeleted == 1 {
			plural = ""
		}
		return CliResult{Text: fmt.Sprintf("deleted %d image%s from %s", res.ImagesDeleted, plural, docID), ExitCode: 0, Ok: true}, nil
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

// replyFlagsWithValue are flags that consume the NEXT arg; standalone
// flags are dropped alone.
var replyValueFlags = []string{"--quote", "-q", "--file", "--attach", "--attach-name", "--attach-text", "--attach-text-content", "--attach-bytes", "--bytes-b64", "--bytes-mime", "--generate-image", "--size"}
var replyStandaloneFlags = []string{"--send-anyway", "--continue", "--also"}

// stripReplyFlags removes known reply flags + their values from the
// positional args (cli.ts parseArgs parity).
func stripReplyFlags(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if hasString(replyValueFlags, a) {
			i++ // skip the flag's value
			continue
		}
		if hasString(replyStandaloneFlags, a) || strings.HasPrefix(a, "--") {
			continue
		}
		out = append(out, a)
	}
	return out
}

func hasString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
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

// cliCardAdd parses card add's positional args + flags and calls Store.CardAdd.
// args shape: ["add", "<board_id>", "<title>", "--column", "<col_id>", ...]
func cliCardAdd(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	if len(args) < 3 {
		return CliResult{Text: `usage: card add <board_id> "<title>" --column <col_id> [--description "..."] [--assign <id>]`, ExitCode: 1}, nil
	}
	boardID, title := args[1], args[2]
	column := flagValue(args, "--column")
	if column == "" {
		return CliResult{Text: "card add: --column <col_id> required", ExitCode: 1}, nil
	}
	desc := flagValue(args, "--description")
	assignee := flagValue(args, "--assign")
	id, err := env.Store.CardAdd(ctx, env.Redis, env.Sink, env.AgentID, env.CompanyID,
		boardID, title, column, desc, assignee)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	return CliResult{Text: fmt.Sprintf("added card %s: %s", id, title), ExitCode: 0, Ok: true}, nil
}

// cliEmail dispatches email whoami / inbox / show / send / reply / contacts.
func cliEmail(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	if len(args) == 0 {
		return CliResult{Text: "email {whoami|inbox [--unread] [--limit N]|show <conversation_id> [--tail N]|send --to <addr|id>[,...] --subject \"...\" --body \"...\"|reply <message_id> --body \"...\"|contacts [<query>]}", ExitCode: 1}, nil
	}
	switch args[0] {
	case "whoami":
		addr, err := env.Store.EmailWhoami(ctx, env.CompanyID, env.AgentID)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return CliResult{Text: addr, ExitCode: 0, Ok: true}, nil
	case "inbox":
		unread := hasFlag(args, "--unread")
		limit := flagInt(args, "--limit")
		rows, err := env.Store.EmailInbox(ctx, env.CompanyID, env.AgentID, unread, limit)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		if len(rows) == 0 {
			return CliResult{Text: "(no email threads)", ExitCode: 0, Ok: true}, nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%d thread(s):\n", len(rows))
		for _, r := range rows {
			marker := " "
			if r.Unread {
				marker = "*"
			}
			fmt.Fprintf(&b, "  %s %s  %s\n", marker, r.ConversationID, r.Subject)
		}
		return CliResult{Text: b.String(), ExitCode: 0, Ok: true}, nil
	case "show":
		if len(args) < 2 {
			return CliResult{Text: "email show <conversation_id> [--tail N]", ExitCode: 1}, nil
		}
		tail := flagInt(args, "--tail")
		msgs, err := env.Store.EmailThread(ctx, env.CompanyID, args[1], tail)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		var b strings.Builder
		for _, m := range msgs {
			fmt.Fprintf(&b, "[%s] %s: %s\n", m.CreatedAt.Format("2006-01-02 15:04"), m.AuthorID, m.Body)
		}
		return CliResult{Text: b.String(), ExitCode: 0, Ok: true}, nil
	case "contacts":
		query := first(args[1:])
		return cliContacts(ctx, env, []string{query})
	default:
		return CliResult{Text: "unknown email subcommand " + args[0], ExitCode: 1}, nil
	}
}

func cliContacts(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	query := ""
	if len(args) > 0 {
		query = args[0]
	}
	rows, err := env.Store.Contacts(ctx, env.CompanyID, query)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	if len(rows) == 0 {
		return CliResult{Text: "(no contacts)", ExitCode: 0, Ok: true}, nil
	}
	var b strings.Builder
	for _, c := range rows {
		fmt.Fprintf(&b, "  %-20s %s\n", c.ID, c.Email)
	}
	return CliResult{Text: b.String(), ExitCode: 0, Ok: true}, nil
}
