// cumora CLI — unified command dispatch (cli.ts cmd* parity, minimal
// cloud-side surface). Every subcommand renders the same text/exit-code
// contract the Node CLI produces so the agent prompt behavior is
// identical. The full 6000-line cli.ts surface is a documented P0 gap;
// each command here is a faithful port of its Node sibling.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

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
		op := first(args)
		switch op {
		case "note":
			return cliMemoryNote(ctx, env, args)
		case "pin", "delete", "rm":
			return cliMemoryPinDelete(ctx, env, args)
		default: // list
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
		}
	case "docs":
		text, err := Doc(ctx, env.Store, env.CompanyID, false)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return CliResult{Text: text, ExitCode: 0, Ok: true}, nil
	case "doc":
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
		text, err := Kanban(ctx, env.Store, env.Redis, env.AgentID, env.CompanyID, op2, arg1, arg2, false)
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
			if err := env.Store.CardAssign(ctx, env.CompanyID, id, "null"); err != nil {
				return CliResult{Text: err.Error(), ExitCode: 1}, nil
			}
			return CliResult{Text: "unclaimed card " + id, ExitCode: 0, Ok: true}, nil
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
	case "pull-group":
		return cliPullGroup(ctx, env, args)
	case "palette":
		return CliResult{Text: "image generation not configured on this host", ExitCode: 1}, nil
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
		res, err := DocCreate(ctx, env.Store, env.DocRooms, env.Redis, env.AgentID, env.CompanyID, title, body, force)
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
		text := strings.Join(args[2:], " ")
		res, err := env.DocRooms.ApplyAgentEdit(ctx, docID, env.AgentID, []document.AgentEditOp{{Kind: "append", Text: text}})
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		_ = res
		publishDocChanged(ctx, env.Redis, env.CompanyID, docID, "document.updated")
		return CliResult{Text: fmt.Sprintf("appended %d chars to %s", len(text), docID), ExitCode: 0, Ok: true}, nil
	case "prepend":
		if len(args) < 3 {
			return CliResult{Text: `doc prepend <document_id> "<text>"`, ExitCode: 1}, nil
		}
		docID := args[1]
		text := strings.Join(args[2:], " ")
		res, err := env.DocRooms.ApplyAgentEdit(ctx, docID, env.AgentID, []document.AgentEditOp{{Kind: "prepend", Text: text}})
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		_ = res
		publishDocChanged(ctx, env.Redis, env.CompanyID, docID, "document.updated")
		return CliResult{Text: fmt.Sprintf("prepended %d chars to %s", len(text), docID), ExitCode: 0, Ok: true}, nil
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
		return CliResult{Text: fmt.Sprintf("replaced %d occurrence in %s", r.Replaced, docID), ExitCode: 0, Ok: true}, nil
	case "rename":
		if len(args) < 3 {
			return CliResult{Text: `doc rename <document_id> "<title>"`, ExitCode: 1}, nil
		}
		docID := args[1]
		title := strings.Join(args[2:], " ")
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
		return CliResult{Text: fmt.Sprintf("renamed document %s to %q", docID, title), ExitCode: 0, Ok: true}, nil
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
		return CliResult{Text: fmt.Sprintf("deleted document %s", docID), ExitCode: 0, Ok: true}, nil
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

// publishDocChanged fires the cumora:docs event so live WS clients refresh.
func publishDocChanged(ctx context.Context, r RedisAccess, companyID, docID, kind string) {
	if r == nil {
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"type": kind, "companyId": companyID, "documentId": docID,
	})
	_ = r.Publish(ctx, "cumora:docs", string(payload))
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
	id, err := env.Store.MemoryNote(ctx, env.AgentID, env.CompanyID, body, about, kind, "")
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	_, _ = env.Store.Pool.Exec(ctx,
		`INSERT INTO agent_log (id, agent_id, kind, body) VALUES ($1,$2,'note',$3)`,
		"log-"+shortID(), env.AgentID, "noted: "+body[:min(len(body), 120)])
	return CliResult{Text: "saved memory " + id, ExitCode: 0, Ok: true}, nil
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
	subject := flagValue(args, "--subject")
	body := flagValue(args, "--body")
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
	body := flagValue(args, "--body")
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
	title := flagValue(args, "--title")
	posStr := flagValue(args, "--position")
	if title == "" && posStr == "" {
		return CliResult{Text: "nothing to update — pass --title or --position", ExitCode: 1}, nil
	}
	var res struct{ Title string; Position int }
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
		"type": "board.cli", "kind": "column.updated",
		"companyId": env.CompanyID, "boardId": boardID, "columnId": columnID, "actorId": env.AgentID,
	})
	_ = env.Redis.Publish(ctx, "cumora:boards", string(payload))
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
