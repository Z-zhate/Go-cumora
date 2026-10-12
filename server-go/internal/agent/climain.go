// cgpool CLI — unified command dispatch (cli.ts cmd* parity, minimal
// cloud-side surface). Every subcommand renders the same text/exit-code
// contract the Node CLI produces so the agent prompt behavior is
// identical. The full 6000-line cli.ts surface is a documented P0 gap;
// each command here is a faithful port of its Node sibling.
package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"

	"github.com/cuczhangyi/go-cumora/server-go/internal/document"
	"strconv"
	"strings"
	"time"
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
	// Embedder vectorizes memory notes at write time (embeddings.ts
	// parity; nil → vector stays NULL, backfill fills later).
	Embedder Embedder
}

// CliSideEffect is the structured observable mutation returned by Node
// cli-result.ts. Unknown fields are deliberately allowed in the map so
// individual commands can preserve their command-specific payload.
type CliSideEffect map[string]any

// CliResult is the outcome of one command (exit code 1 = error, 2 = HELD).
type CliResult struct {
	Text        string          `json:"text"`
	ExitCode    int             `json:"exitCode"`
	Ok          bool            `json:"ok"`
	SideEffects []CliSideEffect `json:"sideEffects,omitempty"`
}

func cliWithSideEffect(res CliResult, event, command string, fields map[string]any) CliResult {
	effect := CliSideEffect{"event": event, "command": command}
	for k, v := range fields {
		effect[k] = v
	}
	res.SideEffects = []CliSideEffect{effect}
	return res
}

func cardSideEffect(op string) string {
	switch op {
	case "claim":
		return "kanban.card_claimed"
	case "move":
		return "kanban.card_moved"
	case "assign":
		return "kanban.card_assigned"
	case "comment":
		return "kanban.comment_created"
	case "delete", "rm":
		return "kanban.card_deleted"
	case "delete-comment", "rm-comment":
		return "kanban.comment_deleted"
	default:
		return "kanban.card_updated"
	}
}

func cliGenericClaim(args []string, mode string) CliResult {
	what := strings.TrimSpace(first(args))
	if what == "" {
		return CliResult{Text: fmt.Sprintf("usage: %s \"<what you're claiming>\" [--in <conversation_id>]", mode), ExitCode: 1}
	}
	if mode == "unclaim" {
		return CliResult{Text: "ok — nothing to release. Cgpool no longer uses generic claims; just post, the server settles races.", ExitCode: 0, Ok: true}
	}
	return CliResult{Text: "Claiming a turn / game slot / activity is not a thing anymore. Do NOT reserve a position and wait for it.", ExitCode: 1}
}

// RunCLI parses argv (leading --as <id> handled by the caller) and
// dispatches the subcommand. Commands return the rendered text the
// agent sees.
func RunCLI(ctx context.Context, env *CliEnv, argv []string) (CliResult, error) {
	if len(argv) == 0 {
		return CliResult{Text: "usage: cgpool <command> [args]", ExitCode: 1}, nil
	}
	cmd := argv[0]
	args := argv[1:]
	log := func(format string, a ...any) {
		if env.Logger != nil {
			env.Logger(format, a...)
		}
	}
	switch cmd {
	case "help", "--help", "-h":
		return cliHelp(), nil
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
		op := first(args)
		if op == "" {
			if len(args) == 0 {
				return CliResult{Text: "usage: memory <list|note|pin|delete> [...]", ExitCode: 1}, nil
			}
			op = "list"
		}
		if strings.HasPrefix(op, "-") {
			op = "list"
		}
		switch op {
		case "note":
			return cliMemoryNote(ctx, env, args)
		case "pin", "delete", "rm":
			return cliMemoryPinDelete(ctx, env, args)
		case "list":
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
		default:
			return CliResult{Text: "usage: memory <list|note|pin|delete> [...]", ExitCode: 1}, nil
		}
	case "docs":
		text, err := Doc(ctx, env.Store, env.CompanyID, false)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return CliResult{Text: text, ExitCode: 0, Ok: true}, nil
	case "doc":
		if len(args) == 0 {
			text, err := Doc(ctx, env.Store, env.CompanyID, false)
			if err != nil {
				return CliResult{Text: err.Error(), ExitCode: 1}, nil
			}
			return CliResult{Text: text, ExitCode: 0, Ok: true}, nil
		}
		return cliDoc(ctx, env, args)
	case "kanban":
		op := first(args)
		if op == "edit-column" || op == "rename-column" || op == "update-column" {
			return cliKanbanEditColumn(ctx, env, args)
		}
		if op == "mentions" {
			return cliKanbanMentions(ctx, env, args)
		}
		op2, arg1, arg2 := first(args), second(args), third(args)
		if op2 == "create" || op2 == "new" {
			title := unescapeChat(arg1)
			if title == "" {
				return CliResult{Text: `usage: kanban create "<title>" [--description "..."]`, ExitCode: 1}, nil
			}
			id, err := env.Store.BoardCreate(ctx, env.Redis, env.AgentID, env.CompanyID, title, "")
			if err != nil {
				return CliResult{Text: err.Error(), ExitCode: 1}, nil
			}
			return cliWithSideEffect(CliResult{Text: fmt.Sprintf("created board %s: %s", id, title), ExitCode: 0, Ok: true},
				"kanban.board_created", "kanban create",
				map[string]any{"boardId": id, "actorId": env.AgentID, "companyId": env.CompanyID, "title": title, "visibleToUser": true}), nil
		}
		text, err := Kanban(ctx, env.Store, env.Redis, env.AgentID, env.CompanyID, op2, arg1, arg2, hasFlag(args, "--json"))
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
		if op == "unclaim" {
			// card unclaim <card_id> — clears the assignee.
			id := second(args)
			if id == "" {
				return CliResult{Text: "usage: card unclaim <card_id>", ExitCode: 1}, nil
			}
			if err := env.Store.CardAssign(ctx, env.Redis, env.AgentID, env.CompanyID, id, "null"); err != nil {
				return CliResult{Text: err.Error(), ExitCode: 1}, nil
			}
			return cliWithSideEffect(CliResult{Text: "unclaimed card " + id, ExitCode: 0, Ok: true}, "kanban.card_assigned", "card unclaim", map[string]any{"cardId": id, "actorId": env.AgentID, "companyId": env.CompanyID}), nil
		}
		arg1, arg2 := second(args), third(args)
		text, err := Card(ctx, env.Store, env.Redis, env.Sink, env.AgentID, env.CompanyID, op, arg1, arg2, hasFlag(args, "--json"))
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		res := CliResult{Text: text, ExitCode: 0, Ok: true}
		if op == "ls" || op == "list" || op == "show" {
			return res, nil
		}
		return cliWithSideEffect(res, cardSideEffect(op), "card "+op, map[string]any{"cardId": arg1, "actorId": env.AgentID, "companyId": env.CompanyID}), nil
	case "calendar":
		op := first(args)
		if op == "" || op == "list" {
			all := hasFlag(args, "--all")
			status := flagValue(args, "--status")
			text, err := Calendar(ctx, env.Store, env.CompanyID, env.AgentID, all, status, hasFlag(args, "--json"))
			if err != nil {
				return CliResult{Text: err.Error(), ExitCode: 1}, nil
			}
			return CliResult{Text: text, ExitCode: 0, Ok: true}, nil
		}
		if op == "create" {
			title := strings.TrimSpace(strings.Join(args[1:], " "))
			at := flagValue(args, "--at")
			if i := strings.Index(title, " --"); i >= 0 {
				title = strings.TrimSpace(title[:i])
			}
			if title == "" {
				return CliResult{Text: `usage: calendar create "<title>" --at <iso>`, ExitCode: 1}, nil
			}
			when, err := time.Parse(time.RFC3339, at)
			if err != nil {
				return CliResult{Text: "invalid --at: " + at, ExitCode: 1}, nil
			}
			// Leave kind empty when not given: CalendarCreate infers
			// agent_task from --assignee/--prompt, and a hardcoded
			// "personal" here would silently defeat that (a task event
			// that never dispatches).
			kind := flagValue(args, "--kind")
			if kind != "" && kind != "personal" && kind != "agent_task" {
				return CliResult{Text: "--kind must be personal|agent_task", ExitCode: 1}, nil
			}
			if kind == "agent_task" && flagValue(args, "--assignee") == "" {
				return CliResult{Text: "agent_task events need an --assignee", ExitCode: 1}, nil
			}
			id, err := CalendarCreate(ctx, env.Store, env.Redis, env.AgentID, env.CompanyID, CalendarCreateArgs{Title: title, StartAt: when, Kind: kind, AssigneeID: flagValue(args, "--assignee"), AgentPrompt: flagValue(args, "--prompt"), TargetConvo: flagValue(args, "--in"), Force: hasFlag(args, "--force"), IsPrivate: hasFlag(args, "--private")})
			if err != nil {
				return CliResult{Text: err.Error(), ExitCode: 1}, nil
			}
			return cliWithSideEffect(CliResult{Text: "created calendar event " + id, ExitCode: 0, Ok: true}, "calendar.event_created", "calendar create", map[string]any{"calendarEventId": id, "actorId": env.AgentID, "companyId": env.CompanyID}), nil
		}
		if op == "run-now" {
			msg, err := CalendarRunNow(ctx, env.Store, env.Redis, env.CompanyID, env.AgentID, second(args))
			if err != nil {
				return CliResult{Text: err.Error(), ExitCode: 1}, nil
			}
			return cliWithSideEffect(CliResult{Text: msg, ExitCode: 0, Ok: true}, "calendar.event_dispatched", "calendar run-now", map[string]any{"calendarEventId": second(args), "actorId": env.AgentID, "companyId": env.CompanyID}), nil
		}
		if op == "update" || op == "edit" {
			fields := map[string]string{}
			for _, key := range []string{"title", "description", "kind", "assignee", "prompt", "in", "at", "end", "status"} {
				if v := flagValue(args, "--"+key); v != "" {
					fields[key] = v
				}
			}
			msg, err := CalendarUpdate(ctx, env.Store, env.Redis, env.AgentID, env.CompanyID, second(args), fields, map[string]bool{"private": hasFlag(args, "--private"), "public": hasFlag(args, "--public")})
			if err != nil {
				return CliResult{Text: err.Error(), ExitCode: 1}, nil
			}
			return cliWithSideEffect(CliResult{Text: msg, ExitCode: 0, Ok: true}, "calendar.event_updated", "calendar "+op, map[string]any{"calendarEventId": second(args), "actorId": env.AgentID, "companyId": env.CompanyID}), nil
		}
		if op == "cancel" || op == "delete" {
			if err := CalendarCancel(ctx, env.Store, env.Redis, env.AgentID, env.CompanyID, second(args), op == "delete"); err != nil {
				return CliResult{Text: err.Error(), ExitCode: 1}, nil
			}
			word := op + "d"
			if op == "cancel" {
				word = "cancelled"
			}
			event := "calendar.event_cancelled"
			if op == "delete" {
				event = "calendar.event_deleted"
			}
			return cliWithSideEffect(CliResult{Text: word + " " + second(args), ExitCode: 0, Ok: true}, event, "calendar "+op, map[string]any{"calendarEventId": second(args), "actorId": env.AgentID, "companyId": env.CompanyID}), nil
		}
		if op == "dispatches" {
			msg, err := CalendarDispatches(ctx, env.Store, env.CompanyID, second(args), hasFlag(args, "--json"))
			if err != nil {
				return CliResult{Text: err.Error(), ExitCode: 1}, nil
			}
			return CliResult{Text: msg, ExitCode: 0, Ok: true}, nil
		}
	case "dm":
		return cliDM(ctx, env, args)
	case "skills":
		return cliSkills(ctx, env, args)
	case "workspace":
		return cliWorkspace(ctx, env, args)
	case "poll":
		return cliPoll(ctx, env, args)
	case "ack":
		return cliAck(ctx, env, args)
	case "participants":
		return cliParticipants(ctx, env, args)
	case "conversations":
		return cliConversations(ctx, env, args, "")
	case "groups":
		return cliConversations(ctx, env, args, "group")
	case "directs":
		return cliConversations(ctx, env, args, "direct")
	case "members":
		return cliMembers(ctx, env, args)
	case "messages":
		return cliMessages(ctx, env, args)
	case "thread":
		return cliThread(ctx, env, args)
	case "topic":
		return cliTopicRead(ctx, env, args)
	case "topic-set":
		return cliTopicSet(ctx, env, args)
	case "rename":
		return cliRename(ctx, env, args)
	case "mute":
		if first(args) == "list" || len(args) == 0 {
			return cliMuteList(ctx, env, args)
		}
		return CliResult{Text: "usage: mute list", ExitCode: 1}, nil
	case "leave":
		return cliLeave(ctx, env, args)
	case "invite":
		return cliInvite(ctx, env, args)
	case "kick":
		return cliKick(ctx, env, args)
	case "climate":
		return cliClimateRead(ctx, env, args)
	case "log":
		return cliLog(ctx, env, args)
	case "tools-log":
		return cliToolsLog(ctx, env, args)
	case "participants-status":
		return cliStatusList(ctx, env, args)
	case "search":
		return cliSearch(ctx, env, args[1:])
	case "follow":
		return cliFollow(ctx, env, args)
	case "convening":
		return cliConveningInfo(ctx, env, args)
	case "avatar":
		return cliAvatarShow(ctx, env, args)
	case "ship":
		return cliShip(ctx, env, args)
	case "tasks":
		return cliTasks(ctx, env, args)
	case "react":
		return cliReact(ctx, env, args)
	case "claim":
		return cliGenericClaim(args, "claim"), nil
	case "unclaim":
		return cliGenericClaim(args, "unclaim"), nil
	case "palette":
		return CliResult{Text: "image generation not configured on this host", ExitCode: 1}, nil
	case "image":
		return cliImage(ctx, env, args)
	case "email":
		return cliEmail(ctx, env, args)
	case "contacts":
		return cliContacts(ctx, env, args)
	case "whoami":
		return cliTopWhoami(ctx, env, args)
	case "ws":
		// `ws` is the Node alias for workspace introspection over the CLI;
		// in the Go tier it maps to the same workspace surface.
		return cliWorkspace(ctx, env, args)
	default:
		log("unknown cgpool subcommand %q", cmd)
		return CliResult{Text: fmt.Sprintf("unknown subcommand: %s\nrun \"cgpool help\" for usage", cmd), ExitCode: 1}, nil
	}
	return CliResult{Text: fmt.Sprintf("unknown subcommand: %s\nrun \"cgpool help\" for usage", cmd), ExitCode: 1}, nil
}

func cliHelp() CliResult {
	return CliResult{Text: "cgpool — introspect the whole app + manage your private workspace, memory, tasks, log\n\ncommands: whoami participants conversations groups directs members messages thread convening search tools-log participants-status memory climate log workspace ws tasks calendar inbox glance ack mute follow ship reply leave kick invite topic topic-set rename avatar skills email poll contacts claim unclaim kanban card doc react dm pull-group palette image", ExitCode: 0, Ok: true}
}
func cliSkills(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	op := first(args)
	if op == "" {
		op = "list"
	}
	switch op {
	case "list":
		text, err := SkillList(ctx, env.Store, env.AgentID, hasFlag(args, "--json"))
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return CliResult{Text: text, ExitCode: 0, Ok: true}, nil
	case "read":
		name := second(args)
		if name == "" {
			return CliResult{Text: "usage: skills read <name> [<sub-path>]", ExitCode: 1}, nil
		}
		text, err := env.Store.SkillRead(ctx, env.AgentID, name, third(args))
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return CliResult{Text: text, ExitCode: 0, Ok: true}, nil
	case "create":
		name, description := second(args), third(args)
		if name == "" || description == "" {
			return CliResult{Text: `usage: skills create <name> "<description>"  (name: lowercase a-z, 0-9, hyphens; description: ≤1024 chars)`, ExitCode: 1}, nil
		}
		if e := ValidateSkillName(name); e != "" {
			return CliResult{Text: e, ExitCode: 1}, nil
		}
		if len(description) > 1024 {
			return CliResult{Text: "description must be ≤ 1024 characters", ExitCode: 1}, nil
		}
		path, err := env.Store.SkillCreate(ctx, env.AgentID, env.CompanyID, name, description)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		text := fmt.Sprintf("created skill %q at %s\n\nflesh it out: cgpool workspace edit %s \"<old>\" \"<new>\"\nadd scripts:  cgpool workspace write skills/%s/scripts/<file>.py \"<body>\"\nread it back: cgpool skills read %s", name, path, path, name, name)
		return cliWithSideEffect(CliResult{Text: text, ExitCode: 0, Ok: true}, "skill.created", "skills create", map[string]any{"agentId": env.AgentID, "skillName": name, "path": path}), nil
	case "delete":
		name := second(args)
		if name == "" {
			return CliResult{Text: "usage: skills delete <name>", ExitCode: 1}, nil
		}
		count, err := env.Store.SkillDelete(ctx, env.AgentID, name)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		text := fmt.Sprintf("deleted skill %q (%d files removed)", name, count)
		return cliWithSideEffect(CliResult{Text: text, ExitCode: 0, Ok: true}, "skill.deleted", "skills delete", map[string]any{"agentId": env.AgentID, "skillName": name, "fileCount": count}), nil
	case "search":
		query := strings.TrimSpace(strings.Join(args[1:], " "))
		if query == "" {
			return CliResult{Text: "usage: skills search <query>", ExitCode: 1}, nil
		}
		if strings.TrimSpace(os.Getenv("SKILLHUB_URL")) == "" {
			return CliResult{Text: "SkillHub URL not configured — set SKILLHUB_URL on the server", ExitCode: 1}, nil
		}
		hits, err := SkillHubSearch(ctx, query, os.Getenv("SKILLHUB_URL"))
		if err != nil {
			return CliResult{Text: "skills search failed: " + err.Error(), ExitCode: 1}, nil
		}
		if hasFlag(args, "--json") {
			b, _ := json.MarshalIndent(hits, "", "  ")
			return CliResult{Text: string(b), ExitCode: 0, Ok: true}, nil
		}
		if len(hits) == 0 {
			return CliResult{Text: fmt.Sprintf("(no skills found matching %q)", query), ExitCode: 0, Ok: true}, nil
		}
		lines := make([]string, 0, len(hits))
		for _, h := range hits {
			meta := strings.TrimSpace(strings.Trim(strings.Join([]string{h.Version, h.Author}, " · "), " ·"))
			tag := h.InstallURL
			if tag == "" {
				tag = h.Name
			}
			lines = append(lines, fmt.Sprintf("  %s%s\n    %s\n    → cgpool skills install %s", h.Name, func() string {
				if meta == "" {
					return ""
				}
				return "  (" + meta + ")"
			}(), h.Description, tag))
		}
		return CliResult{Text: strings.Join(lines, "\n\n"), ExitCode: 0, Ok: true}, nil
	case "install":
		id := second(args)
		if id == "" {
			return CliResult{Text: "usage: skills install <skill_id_or_install_url>", ExitCode: 1}, nil
		}
		name, count, err := env.Store.SkillInstall(ctx, env.AgentID, id, os.Getenv("SKILLHUB_URL"))
		if err != nil {
			return CliResult{Text: "skills install failed: " + err.Error(), ExitCode: 1}, nil
		}
		text := fmt.Sprintf("installed skill %q (%d files)\nread it with: cgpool skills read %s", name, count, name)
		return cliWithSideEffect(CliResult{Text: text, ExitCode: 0, Ok: true}, "skill.installed", "skills install", map[string]any{"agentId": env.AgentID, "skillName": name, "fileCount": count, "source": id}), nil
	default:
		return CliResult{Text: "usage: skills list|read|create|search|install|delete", ExitCode: 1}, nil
	}
}

func cliImage(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	if len(args) == 0 || first(args) != "generate" {
		return CliResult{Text: `usage: image generate "<prompt>" [--size square|wide|tall] [--as <id>] [--json]`, ExitCode: 1}, nil
	}
	prompt := strings.TrimSpace(strings.Join(stripImageGenFlags(stripReplyFlags(args[1:])), " "))
	if prompt == "" {
		return CliResult{Text: `usage: image generate "<prompt>" [--size square|wide|tall]`, ExitCode: 1}, nil
	}
	apiKey, _, _ := imageGenConfig()
	if apiKey == "" {
		return CliResult{Text: "image generation not configured on this host", ExitCode: 1}, nil
	}
	return cliImageGenerate(ctx, env.Store, prompt, flagValue(args, "--size"), flagValue(args, "--json") != "")
}

func cliReply(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	if len(args) < 2 {
		return CliResult{Text: "reply <conversationId> <body>", ExitCode: 1}, nil
	}
	convoID := args[0]
	// Body = positional args only; every known flag + its value is
	// stripped (parseArgs parity — flags never leak into the message).
	body := unescapeChat(strings.Join(stripReplyFlags(args[1:]), " "))
	if f := flagValue(args, "--file"); f != "" {
		b, err := env.Store.WorkspaceRead(ctx, env.AgentID, f)
		if err != nil {
			return CliResult{Text: "read file: " + err.Error(), ExitCode: 1}, nil
		}
		body = b
	}
	// Attachment flavors (--generate-image calls DashScope when
	// DASHSCOPE_API_KEY is set, else the legacy 503 text):
	//   --attach <workspace path>[,<workspace path>…]
	//     .md/.markdown/.txt files become pinned Document cards (the
	//     reply body gains the doc_<id> token the frontend renders);
	//     attachment JSONB is a single object).
	//   --attach-text <filename> <content>
	//   --attach-bytes <filename> --bytes-b64 <b64> [--bytes-mime <mime>]
	var attachment map[string]any
	var docRefs []string
	switch {
	case flagValue(args, "--generate-image") != "":
		genPrompt := strings.TrimSpace(flagValue(args, "--generate-image"))
		if genPrompt == "" {
			genPrompt = "an illustration"
		}
		data, mime, err := GenerateImage(ctx, genPrompt, flagValue(args, "--size"))
		if err != nil {
			return CliResult{Text: "generate image: " + err.Error(), ExitCode: 1}, nil
		}
		att, err := materializeBytes(ctx, env.Store, data, fmt.Sprintf("generated-%d.png", time.Now().UnixNano()), mime)
		if err != nil {
			return CliResult{Text: "generate image: " + err.Error(), ExitCode: 1}, nil
		}
		attachment = att
	case flagValue(args, "--attach") != "":
		for _, p := range strings.Split(flagValue(args, "--attach"), ",") {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if docableExt(workspaceExt(p)) {
				docID, err := createWorkspaceDoc(ctx, env, convoID, p)
				if err != nil {
					return CliResult{Text: "attach " + p + ": " + err.Error(), ExitCode: 1}, nil
				}
				docRefs = append(docRefs, docID)
				continue
			}
			if attachment != nil {
				return CliResult{Text: "only one file attachment per reply — " + p + " doesn't fit; put additional files in Documents or send separate replies", ExitCode: 1}, nil
			}
			att, err := env.Store.MaterializeWorkspaceAttachment(ctx, env.AgentID, p)
			if err != nil {
				return CliResult{Text: "attach " + p + ": " + err.Error(), ExitCode: 1}, nil
			}
			attachment = att
		}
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
		att, err := materializeBytes(ctx, env.Store, []byte(content), filename, "")
		if err != nil {
			return CliResult{Text: "attach-text: " + err.Error(), ExitCode: 1}, nil
		}
		attachment = att
	case flagValue(args, "--attach-bytes") != "":
		filename := flagValue(args, "--attach-bytes")
		b64 := flagValue(args, "--bytes-b64")
		if filename == "" || b64 == "" {
			return CliResult{Text: `--attach-bytes requires a filename and --bytes-b64 "<base64>"`, ExitCode: 1}, nil
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
		if err != nil {
			return CliResult{Text: "attach-bytes: invalid base64: " + err.Error(), ExitCode: 1}, nil
		}
		att, err := materializeBytes(ctx, env.Store, raw, filename, strings.ToLower(flagValue(args, "--bytes-mime")))
		if err != nil {
			return CliResult{Text: "attach-bytes: " + err.Error(), ExitCode: 1}, nil
		}
		attachment = att
	}
	if len(docRefs) > 0 {
		body = strings.TrimSpace(body + "\n\n" + strings.Join(docRefs, " "))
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
	return CliResult{Text: fmt.Sprintf("posted (seq=%d)", res.Seq), ExitCode: 0, Ok: true, SideEffects: []CliSideEffect{{"event": "message.posted", "command": "reply", "medium": "chat", "conversationId": convoID, "messageId": res.MessageID, "sequence": res.Seq, "visibleToUser": true}}}, nil
}

func cliDoc(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	if len(args) == 0 {
		return CliResult{Text: "doc {ls|create|read|append|prepend|image|image-delete|replace|rename|delete} ...", ExitCode: 1}, nil
	}
	switch args[0] {
	case "create", "new":
		// Node syntax: doc create "<title>" [--body "..."] — body optional.
		if len(args) < 2 {
			return CliResult{Text: `usage: doc create "<title>" [--body "..."]`, ExitCode: 1}, nil
		}
		title := unescapeChat(args[1])
		body := unescapeChat(flagValue(args, "--body"))
		res, err := DocCreate(ctx, env.Store, env.DocRooms, env.Redis, env.AgentID, env.CompanyID, title, body, hasFlag(args, "--force"))
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		if res.Held {
			return CliResult{Text: res.Reason, ExitCode: 2}, nil
		}
		return cliWithSideEffect(CliResult{Text: fmt.Sprintf("created document %s: %s", res.DocID, title), ExitCode: 0, Ok: true},
			"document.created", "doc create",
			map[string]any{"documentId": res.DocID, "actorId": env.AgentID, "companyId": env.CompanyID, "title": title, "bodyLength": len(body), "visibleToUser": true}), nil
	case "replace-block":
		if len(args) < 3 {
			return CliResult{Text: `doc replace-block <document_id> --anchor "..." "<markdown>"`, ExitCode: 1}, nil
		}
		docID, anchor := args[1], flagValue(args, "--anchor")
		text := strings.Join(args[2:], " ")
		if text == "" {
			text = flagValue(args, "--text")
		}
		if anchor == "" || text == "" || env.DocRooms == nil {
			return CliResult{Text: `doc replace-block <document_id> --anchor "..." "<markdown>"`, ExitCode: 1}, nil
		}
		r, err := env.DocRooms.ApplyAgentEdit(ctx, docID, env.AgentID, []document.AgentEditOp{{Kind: "replaceBlock", AnchorText: anchor, Text: text}})
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		if r.BlocksReplaced == 0 {
			return CliResult{Text: fmt.Sprintf("no block containing %q in %s", anchor, docID), ExitCode: 1}, nil
		}
		publishDocChanged(ctx, env.Redis, env.CompanyID, docID, "document.updated")
		return cliWithSideEffect(CliResult{Text: "replaced 1 block in " + docID, ExitCode: 0, Ok: true}, "document.updated", "doc replace-block", map[string]any{"documentId": docID, "actorId": env.AgentID, "companyId": env.CompanyID}), nil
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
		return cliWithSideEffect(CliResult{Text: fmt.Sprintf("inserted image into %s %s", docID, where), ExitCode: 0, Ok: true}, "document.updated", "doc image", map[string]any{"documentId": docID, "actorId": env.AgentID, "companyId": env.CompanyID}), nil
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
		return cliWithSideEffect(CliResult{Text: fmt.Sprintf("deleted %d image%s from %s", res.ImagesDeleted, plural, docID), ExitCode: 0, Ok: true}, "document.updated", "doc image-delete", map[string]any{"documentId": docID, "actorId": env.AgentID, "companyId": env.CompanyID}), nil
	case "read", "show":
		if len(args) < 2 {
			return CliResult{Text: "doc read <document_id>", ExitCode: 1}, nil
		}
		docID := args[1]
		title, body, err := readDocText(ctx, env, docID)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		if body == "" {
			body = "(empty)"
		}
		return CliResult{Text: fmt.Sprintf("# %s  (%s)\n\n%s", title, docID, body), ExitCode: 0, Ok: true}, nil
	case "append":
		if len(args) < 3 {
			return CliResult{Text: `doc append <document_id> "<text>"`, ExitCode: 1}, nil
		}
		docID := args[1]
		text := unescapeChat(strings.Join(args[2:], " "))
		res, err := env.DocRooms.ApplyAgentEdit(ctx, docID, env.AgentID, []document.AgentEditOp{{Kind: "append", Text: text}})
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		_ = res
		publishDocChanged(ctx, env.Redis, env.CompanyID, docID, "document.updated")
		return cliWithSideEffect(CliResult{Text: fmt.Sprintf("appended %d chars to %s", len(text), docID), ExitCode: 0, Ok: true}, "document.updated", "doc append", map[string]any{"documentId": docID, "actorId": env.AgentID, "companyId": env.CompanyID}), nil
	case "prepend":
		if len(args) < 3 {
			return CliResult{Text: `doc prepend <document_id> "<text>"`, ExitCode: 1}, nil
		}
		docID := args[1]
		text := unescapeChat(strings.Join(args[2:], " "))
		res, err := env.DocRooms.ApplyAgentEdit(ctx, docID, env.AgentID, []document.AgentEditOp{{Kind: "prepend", Text: text}})
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		_ = res
		publishDocChanged(ctx, env.Redis, env.CompanyID, docID, "document.updated")
		return cliWithSideEffect(CliResult{Text: fmt.Sprintf("prepended %d chars to %s", len(text), docID), ExitCode: 0, Ok: true}, "document.updated", "doc prepend", map[string]any{"documentId": docID, "actorId": env.AgentID, "companyId": env.CompanyID}), nil
	case "replace":
		docID := first(args[1:])
		find := flagValue(args, "--find")
		replace := flagValue(args, "--replace")
		if docID == "" || find == "" {
			return CliResult{Text: `doc replace <document_id> --find "..." --replace "..."`, ExitCode: 1}, nil
		}
		r, err := env.DocRooms.ApplyAgentEdit(ctx, docID, env.AgentID, []document.AgentEditOp{{Kind: "replace", Find: find, Replace: replace}})
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		if r.Replaced == 0 {
			return CliResult{Text: fmt.Sprintf("text not found in %s: %q", docID, find), ExitCode: 1}, nil
		}
		publishDocChanged(ctx, env.Redis, env.CompanyID, docID, "document.updated")
		return cliWithSideEffect(CliResult{Text: fmt.Sprintf("replaced %d occurrence in %s", r.Replaced, docID), ExitCode: 0, Ok: true}, "document.updated", "doc replace", map[string]any{"documentId": docID, "actorId": env.AgentID, "companyId": env.CompanyID}), nil
	case "rename":
		if len(args) < 3 {
			return CliResult{Text: `doc rename <document_id> "<title>"`, ExitCode: 1}, nil
		}
		docID := args[1]
		title := unescapeChat(strings.Join(args[2:], " "))
		tag, err := env.Store.Pool.Exec(ctx,
			`UPDATE documents SET title=$3, updated_at=NOW() WHERE id=$1 AND company_id=$2`,
			docID, env.CompanyID, title[:min200(title)])
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		if tag.RowsAffected() == 0 {
			return CliResult{Text: fmt.Sprintf("document %s not found", docID), ExitCode: 1}, nil
		}
		publishDocChanged(ctx, env.Redis, env.CompanyID, docID, "document.updated")
		return cliWithSideEffect(CliResult{Text: fmt.Sprintf("renamed document %s to %q", docID, title), ExitCode: 0, Ok: true}, "document.updated", "doc rename", map[string]any{"documentId": docID, "actorId": env.AgentID, "companyId": env.CompanyID}), nil
	case "delete", "rm":
		if len(args) < 2 {
			return CliResult{Text: "doc delete <document_id>", ExitCode: 1}, nil
		}
		docID := args[1]
		var createdBy string
		err := env.Store.Pool.QueryRow(ctx,
			`SELECT created_by FROM documents WHERE id=$1 AND company_id=$2 LIMIT 1`, docID, env.CompanyID).Scan(&createdBy)
		if err != nil {
			return CliResult{Text: fmt.Sprintf("document %s not found", docID), ExitCode: 1}, nil
		}
		if createdBy != env.AgentID {
			return CliResult{Text: fmt.Sprintf("only the creator can delete document %s", docID), ExitCode: 1}, nil
		}
		if _, err := env.Store.Pool.Exec(ctx, `DELETE FROM documents WHERE id=$1`, docID); err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		publishDocChanged(ctx, env.Redis, env.CompanyID, docID, "document.deleted")
		return cliWithSideEffect(CliResult{Text: fmt.Sprintf("deleted document %s", docID), ExitCode: 0, Ok: true}, "document.deleted", "doc delete", map[string]any{"documentId": docID, "actorId": env.AgentID, "companyId": env.CompanyID}), nil
	default:
		text, err := Doc(ctx, env.Store, env.CompanyID, false)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return CliResult{Text: text, ExitCode: 0, Ok: true}, nil
	}
}

// readDocText tenant-checks the doc then renders its live Yjs fragment
// as plain text (rooms.ts readDocumentText parity).
func readDocText(ctx context.Context, env *CliEnv, docID string) (title, body string, err error) {
	var companyID string
	e := env.Store.Pool.QueryRow(ctx,
		`SELECT company_id, title FROM documents WHERE id=$1 LIMIT 1`, docID).Scan(&companyID, &title)
	if e != nil || companyID != env.CompanyID {
		return "", "", fmt.Errorf("document %s not found", docID)
	}
	body = env.DocRooms.ReadText(ctx, docID)
	return title, body, nil
}

// publishDocChanged fires the cgpool:docs event so live WS clients refresh.
func publishDocChanged(ctx context.Context, r RedisAccess, companyID, docID, kind string) {
	if r == nil {
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"type": kind, "companyId": companyID, "documentId": docID,
	})
	_ = r.Publish(ctx, "cgpool:docs", string(payload))
}

func cliDM(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	if len(args) < 2 {
		return CliResult{Text: "dm <partnerId> <opening>", ExitCode: 1}, nil
	}
	partner := args[0]
	opening := unescapeChat(strings.Join(args[1:], " "))
	res, err := DM(ctx, env.Store, env.Redis, env.AgentID, partner, "", opening)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	return CliResult{Text: "posted to " + res.ConversationID, ExitCode: 0, Ok: true}, nil
}

func cliPoll(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	if len(args) == 0 {
		return CliResult{Text: "poll create <convoId> <question> --options a,b,c | poll show <messageId> | poll vote <messageId> <option>[,<option>...] [--clear] | poll close <messageId>", ExitCode: 1}, nil
	}
	switch args[0] {
	case "create":
		if len(args) < 3 {
			return CliResult{Text: "poll create <convoId> <question> --options a,b,c", ExitCode: 1}, nil
		}
		opts := splitUnescaped(flagValue(args, "--options"), ",")
		if len(opts) == 0 || (len(opts) == 1 && opts[0] == "") {
			return CliResult{Text: "--options required (comma-separated)", ExitCode: 1}, nil
		}
		mode := flagValue(args, "--mode")
		if mode != "multi" {
			mode = "single"
		}
		messageID, seq, _, err := env.Store.PollCreate(ctx, env.Redis, args[1], env.CompanyID, env.AgentID, unescapeChat(args[2]), mode, opts, parseExpiresIn(args))
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return cliWithSideEffect(CliResult{Text: fmt.Sprintf("poll posted (%s, seq=%d)", messageID, seq), ExitCode: 0, Ok: true}, "message.posted", "poll", map[string]any{"conversationId": args[1], "messageId": messageID, "authorId": env.AgentID, "companyId": env.CompanyID}), nil
	case "show":
		if len(args) < 2 {
			return CliResult{Text: "poll show <messageId>", ExitCode: 1}, nil
		}
		author, poll, tallies, mine, err := env.Store.PollShow(ctx, env.CompanyID, args[1], env.AgentID)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		counts := map[string]PollTally{}
		for _, x := range tallies {
			counts[x.OptionID] = x
		}
		var b strings.Builder
		fmt.Fprintf(&b, "poll %s · by %s · mode=%s\n", args[1], author, poll.Mode)
		if poll.ClosedAt != nil {
			fmt.Fprintf(&b, "closed at %s\n", *poll.ClosedAt)
		} else if poll.ExpiresAt != nil {
			fmt.Fprintf(&b, "expires %s\n", *poll.ExpiresAt)
		} else {
			b.WriteString("open\n")
		}
		b.WriteString(poll.Question + "\n")
		for _, o := range poll.Options {
			t := counts[o.ID]
			mark := ""
			for _, id := range mine {
				if id == o.ID {
					mark = " ← you"
				}
			}
			fmt.Fprintf(&b, "  %s (%d) · %s%s\n", o.ID, t.Count, o.Text, mark)
		}
		return CliResult{Text: strings.TrimSuffix(b.String(), "\n"), ExitCode: 0, Ok: true}, nil
	case "vote":
		if len(args) < 3 {
			return CliResult{Text: "poll vote <messageId> <option>", ExitCode: 1}, nil
		}
		options := strings.Split(args[2], ",")
		if hasFlag(args, "--clear") {
			options = nil
		}
		if err := env.Store.PollVote(ctx, env.Redis, env.CompanyID, args[1], env.AgentID, "agent", options); err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return cliWithSideEffect(CliResult{Text: "voted", ExitCode: 0, Ok: true}, "poll.vote_updated", "poll vote", map[string]any{"messageId": args[1], "actorId": env.AgentID, "companyId": env.CompanyID}), nil
	case "close":
		if len(args) < 2 {
			return CliResult{Text: "poll close <messageId>", ExitCode: 1}, nil
		}
		if err := env.Store.PollClose(ctx, env.Redis, env.CompanyID, args[1], env.AgentID); err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return cliWithSideEffect(CliResult{Text: "poll closed", ExitCode: 0, Ok: true}, "poll.closed", "poll close", map[string]any{"messageId": args[1], "actorId": env.AgentID, "companyId": env.CompanyID}), nil
	default:
		return CliResult{Text: "unknown poll subcommand " + args[0], ExitCode: 1}, nil
	}
}

func parseExpiresIn(args []string) *int {
	v := flagValue(args, "--expires-in")
	if v == "" {
		return nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return nil
	}
	return &n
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
		if len(rows) == 0 {
			return CliResult{Text: fmt.Sprintf("(%s's workspace is empty)", env.AgentID), ExitCode: 0, Ok: true}, nil
		}
		fmt.Fprintf(&b, "%d file(s) in %s's workspace:\n\n", len(rows), env.AgentID)
		for _, r := range rows {
			fmt.Fprintf(&b, "  %-40s %s\n", r.Path, r.UpdatedAt.Format("2006/1/2 15:04:05"))
		}
		return CliResult{Text: strings.TrimSuffix(b.String(), "\n"), ExitCode: 0, Ok: true}, nil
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
		body := strings.Join(args[2:], " ")
		if err := env.Store.WorkspaceWrite(ctx, env.AgentID, args[1], body, env.CompanyID); err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return cliWithSideEffect(CliResult{Text: "wrote " + args[1], ExitCode: 0, Ok: true},
			"workspace.file_written", "workspace write",
			map[string]any{"agentId": env.AgentID, "companyId": env.CompanyID, "path": args[1], "bodyLength": len(body)}), nil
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

// hasFlag reports whether a boolean flag was passed. Accepts both the
// bare form (--flag) and the --flag=true/--flag=value inline form
// (cli-parse.ts parity: `--key` followed by another flag or EOL is a
// boolean true, and `--key=value` carries the value in-token).
func hasFlag(args []string, flag string) bool {
	prefix := flag + "="
	for _, a := range args {
		if a == flag || strings.HasPrefix(a, prefix) {
			return true
		}
	}
	return false
}

// flagValue resolves a value-carrying flag in either the separated
// (`--key value`) or inline (`--key=value`) form. The separated form
// wins when both appear.
func flagValue(args []string, flag string) string {
	inline := flag + "="
	for i := range args {
		if args[i] == flag && i+1 < len(args) {
			return args[i+1]
		}
		if strings.HasPrefix(args[i], inline) {
			return strings.TrimPrefix(args[i], inline)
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
	boardID, title := args[1], unescapeChat(args[2])
	column := flagValue(args, "--column")
	if column == "" {
		return CliResult{Text: "card add: --column <col_id> required", ExitCode: 1}, nil
	}
	desc := unescapeChat(flagValue(args, "--description"))
	assignee := flagValue(args, "--assign")
	id, err := env.Store.CardAdd(ctx, env.Redis, env.Sink, env.AgentID, env.CompanyID,
		boardID, title, column, desc, assignee)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	return cliWithSideEffect(CliResult{Text: fmt.Sprintf("added card %s: %s", id, title), ExitCode: 0, Ok: true}, "kanban.card_created", "card add", map[string]any{"cardId": id, "boardId": boardID, "actorId": env.AgentID, "companyId": env.CompanyID}), nil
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
			if os.Getenv("EMAIL_DOMAIN") == "" {
				return CliResult{Text: "(email feature not configured — set EMAIL_DOMAIN to enable inbound + outbound)", ExitCode: 0, Ok: true}, nil
			}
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
	case "send":
		return cliEmailSend(ctx, env, args)
	case "reply":
		return cliEmailReplyToMessage(ctx, env, args)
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

// cliMemoryNote handles `memory note <body> [--about subject] [--kind kind]`
// (cli.ts cmdMemory note parity — the embedding column is intentionally
// omitted; retrieval degrades to pinned+recent, see embeddings gap).
func cliMemoryNote(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	body := first(args[1:])
	if body == "" {
		return CliResult{Text: `usage: memory note <body> [--about subject] [--kind kind]`, ExitCode: 1}, nil
	}
	about := flagValue(args, "--about")
	kind := flagValue(args, "--kind")
	id, err := env.Store.MemoryNote(ctx, env.Embedder, env.AgentID, env.CompanyID, body, about, kind, "")
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	_, _ = env.Store.Pool.Exec(ctx,
		`INSERT INTO agent_log (id, agent_id, kind, body) VALUES ($1,$2,'note',$3)`,
		"log-"+shortID(), env.AgentID, "noted: "+body[:min(len(body), 120)])
	normalizedKind := NormalizeMemoryKind(kind)
	path := "memory/" + normalizedKind + "/" + id + ".md"
	return cliWithSideEffect(CliResult{Text: "saved memory " + id, ExitCode: 0, Ok: true},
		"memory.written", "memory note",
		map[string]any{"memoryId": id, "path": path, "agentId": env.AgentID, "kind": normalizedKind, "about": about}), nil
}

// cliMemoryPinDelete handles `memory pin <id>` (toggle) and
// `memory delete|rm <id>` (cli.ts cmdMemory pin/delete parity).
func cliMemoryPinDelete(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	op := first(args)
	id := second(args)
	if id == "" {
		return CliResult{Text: "usage: memory pin <id> | memory delete <id>", ExitCode: 1}, nil
	}
	pattern := "memory/%/" + id + ".md"
	if op == "pin" {
		var meta map[string]any
		err := env.Store.Pool.QueryRow(ctx, `
			UPDATE agent_workspace
			   SET meta = COALESCE(meta, '{}'::jsonb)
			            || jsonb_build_object('pinned', NOT COALESCE((meta->>'pinned')::boolean, false))
			 WHERE agent_id = $1 AND path LIKE $2
			 RETURNING meta`, env.AgentID, pattern).Scan(&meta)
		if err != nil {
			return CliResult{Text: fmt.Sprintf("no memory %s for %s", id, env.AgentID), ExitCode: 1}, nil
		}
		pinned, _ := meta["pinned"].(bool)
		return CliResult{Text: fmt.Sprintf("pinned: %v", pinned), ExitCode: 0, Ok: true}, nil
	}
	tag, err := env.Store.Pool.Exec(ctx,
		`DELETE FROM agent_workspace WHERE agent_id=$1 AND path LIKE $2`, env.AgentID, pattern)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	if tag.RowsAffected() == 0 {
		return CliResult{Text: fmt.Sprintf("no memory %s for %s", id, env.AgentID), ExitCode: 1}, nil
	}
	return CliResult{Text: "deleted " + id, ExitCode: 0, Ok: true}, nil
}

// cliEmailSend handles `email send --to <addr|id>[,...] --subject "..."
// --body "..."` (cli.ts cmdEmailSend parity, mock-provider path): finds
// or creates the kind='email' conversation with the recipients as
// members, posts the message through EmailReply's provider plumbing
// (RESEND_API_KEY unset → mock 'sent'), and lands the reply in-thread.
func cliEmailSend(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	toRaw := flagValue(args, "--to")
	subject := unescapeChat(flagValue(args, "--subject"))
	body := unescapeChat(flagValue(args, "--body"))
	if toRaw == "" || subject == "" || body == "" {
		return CliResult{Text: `usage: email send --to <addr|id>[,...] --subject "..." --body "..."`, ExitCode: 1}, nil
	}
	recipients := splitCSV(toRaw)
	if len(recipients) == 0 {
		return CliResult{Text: "email send: no valid recipient in --to", ExitCode: 1}, nil
	}
	messageID, convoID, seq, status, err := env.Store.EmailSendNew(ctx, env.Redis, nil,
		env.CompanyID, env.AgentID, recipients, subject, body)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	_ = messageID
	return CliResult{Text: fmt.Sprintf("sent to %s in %s (seq=%d status=%s)", strings.Join(recipients, ","), convoID, seq, status), ExitCode: 0, Ok: true}, nil
}

func splitCSV(raw string) []string {
	out := []string{}
	for _, p := range strings.Split(raw, ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// cliEmailReplyToMessage handles `email reply <message_id> --body "..."`
// (cli.ts cmdEmailReply parity): locates the original row's conversation,
// verifies membership, then routes through EmailReply.
func cliEmailReplyToMessage(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	replyTo := second(args)
	body := unescapeChat(flagValue(args, "--body"))
	if replyTo == "" || body == "" {
		return CliResult{Text: `usage: email reply <message_id> --body "..."`, ExitCode: 1}, nil
	}
	var convoID string
	err := env.Store.Pool.QueryRow(ctx, `
		SELECT em.conversation_id FROM email_messages em
		  JOIN conversations c ON c.id = em.conversation_id
		 WHERE em.message_id = $1 AND em.company_id = $2`, replyTo, env.CompanyID).Scan(&convoID)
	if err != nil {
		return CliResult{Text: fmt.Sprintf("unknown email message %s", replyTo), ExitCode: 1}, nil
	}
	var members []string
	if err := env.Store.Pool.QueryRow(ctx,
		`SELECT members FROM conversations WHERE id=$1`, convoID).Scan(&members); err == nil {
		member := false
		for _, m := range members {
			if m == env.AgentID {
				member = true
				break
			}
		}
		if !member {
			return CliResult{Text: fmt.Sprintf("%s is not a member of thread %s", env.AgentID, convoID), ExitCode: 1}, nil
		}
	}
	messageID, seq, status, _, err := env.Store.EmailReply(ctx, env.Redis, nil, convoID, env.CompanyID, env.AgentID, body, true)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	_ = messageID
	return CliResult{Text: fmt.Sprintf("replied in %s (seq=%d status=%s)", convoID, seq, status), ExitCode: 0, Ok: true}, nil
}

// cliKanbanEditColumn handles `kanban edit-column|rename-column|
// update-column <board_id> <column_id> [--title "..."] [--position N]`
// (cli.ts:4803 parity). At least one of --title / --position required.
func cliKanbanEditColumn(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	boardID := second(args)
	columnID := third(args)
	if boardID == "" || columnID == "" {
		return CliResult{Text: fmt.Sprintf("usage: kanban %s <board_id> <column_id> [--title \"...\"] [--position N]", first(args)), ExitCode: 1}, nil
	}
	var companyID string
	if err := env.Store.Pool.QueryRow(ctx,
		`SELECT company_id FROM boards WHERE id=$1 LIMIT 1`, boardID).Scan(&companyID); err != nil || companyID != env.CompanyID {
		return CliResult{Text: fmt.Sprintf("board %s not found", boardID), ExitCode: 1}, nil
	}
	title := unescapeChat(flagValue(args, "--title"))
	posStr := flagValue(args, "--position")
	if title == "" && posStr == "" {
		return CliResult{Text: "nothing to update — pass --title or --position", ExitCode: 1}, nil
	}
	var res struct {
		Title    string
		Position int
	}
	if posStr != "" {
		pos := flagInt(args, "--position")
		if title != "" {
			if err := env.Store.Pool.QueryRow(ctx,
				`UPDATE board_columns SET title=$3, position=$4 WHERE id=$2 AND board_id=$1 RETURNING title, position`,
				boardID, columnID, title[:min200(title)], pos).Scan(&res.Title, &res.Position); err != nil {
				return CliResult{Text: fmt.Sprintf("column %s not in board %s", columnID, boardID), ExitCode: 1}, nil
			}
		} else {
			if err := env.Store.Pool.QueryRow(ctx,
				`UPDATE board_columns SET position=$3 WHERE id=$2 AND board_id=$1 RETURNING title, position`,
				boardID, columnID, pos).Scan(&res.Title, &res.Position); err != nil {
				return CliResult{Text: fmt.Sprintf("column %s not in board %s", columnID, boardID), ExitCode: 1}, nil
			}
		}
	} else {
		if err := env.Store.Pool.QueryRow(ctx,
			`UPDATE board_columns SET title=$3 WHERE id=$2 AND board_id=$1 RETURNING title, position`,
			boardID, columnID, title[:min200(title)]).Scan(&res.Title, &res.Position); err != nil {
			return CliResult{Text: fmt.Sprintf("column %s not in board %s", columnID, boardID), ExitCode: 1}, nil
		}
	}
	payload, _ := json.Marshal(map[string]any{
		"type": "board.changed", "kind": "column.updated",
		"companyId": env.CompanyID, "boardId": boardID, "columnId": columnID, "actorId": env.AgentID,
	})
	_ = env.Redis.Publish(ctx, "cgpool:boards", string(payload))
	return CliResult{Text: fmt.Sprintf("updated column %s: %s (pos=%d)", columnID, res.Title, res.Position), ExitCode: 0, Ok: true}, nil
}

// cliKanbanMentions handles `kanban mentions [--peek]` (cli.ts:4896
// parity): unread card mentions since the caller's board_mention_reads
// cursor. Without --peek the cursor advances to NOW().
func cliKanbanMentions(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	peek := hasFlag(args, "--peek")
	var since time.Time
	_ = env.Store.Pool.QueryRow(ctx,
		`SELECT last_read_at FROM board_mention_reads WHERE user_id=$1`, env.AgentID).Scan(&since)
	rows, err := env.Store.Pool.Query(ctx, `
		SELECT c.id, c.title, b.title AS board_title, c.updated_at
		  FROM board_cards c
		  JOIN boards b ON b.id = c.board_id
		 WHERE b.company_id = $1
		   AND c.updated_at > $2
		   AND c.mentions @> to_jsonb($3::text)
		 ORDER BY c.updated_at DESC LIMIT 50`,
		env.CompanyID, since, env.AgentID)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	defer rows.Close()
	type mrow struct{ id, title, boardTitle string }
	var out []mrow
	for rows.Next() {
		var r mrow
		var at time.Time
		if err := rows.Scan(&r.id, &r.title, &r.boardTitle, &at); err == nil {
			out = append(out, r)
		}
	}
	if !peek {
		_, _ = env.Store.Pool.Exec(ctx, `
			INSERT INTO board_mention_reads (user_id, last_read_at) VALUES ($1, NOW())
			 ON CONFLICT (user_id) DO UPDATE SET last_read_at = NOW()`, env.AgentID)
	}
	if len(out) == 0 {
		return CliResult{Text: "(no new kanban mentions)", ExitCode: 0, Ok: true}, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d new mention(s):\n", len(out))
	for _, m := range out {
		fmt.Fprintf(&b, "  [%s] %s — %s\n", m.boardTitle, m.id, m.title)
	}
	return CliResult{Text: b.String(), ExitCode: 0, Ok: true}, nil
}
