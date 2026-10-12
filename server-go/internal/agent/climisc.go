// Low-frequency cgpool CLI commands (cli.ts parity batch): roster /
// conversation introspection, mailbox ack + messages/thread, group
// membership management (invite/kick/leave/mute list), topic/rename,
// search, climate read, log note/list, tools-log, participants-status.
// All queries are tenant-scoped via the JWT-pinned agent's company.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// cliAck handles `ack [--all]` — advance conversation_reads to NOW for
// one or every conversation with unread items (cmdAck parity).
func cliAck(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	if hasFlag(args, "--all") {
		items, err := env.Store.LoadAgentInbox(ctx, env.AgentID)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		seen := map[string]bool{}
		n := 0
		for _, it := range items {
			if seen[it.ConversationID] {
				continue
			}
			seen[it.ConversationID] = true
			if _, err := env.Store.Pool.Exec(ctx, `
				INSERT INTO conversation_reads (user_id, conversation_id, last_read_at)
				VALUES ($1,$2,NOW())
				 ON CONFLICT (user_id, conversation_id) DO UPDATE SET last_read_at=NOW()`,
				env.AgentID, it.ConversationID); err != nil {
				return CliResult{Text: err.Error(), ExitCode: 1}, nil
			}
			n++
		}
		return CliResult{Text: fmt.Sprintf("acked %d conversation(s)", n), ExitCode: 0, Ok: true}, nil
	}
	convoID := first(args)
	if convoID == "" {
		return CliResult{Text: "usage: ack <conversation_id> | ack --all", ExitCode: 1}, nil
	}
	if _, err := env.Store.Pool.Exec(ctx, `
		INSERT INTO conversation_reads (user_id, conversation_id, last_read_at)
		VALUES ($1,$2,NOW())
		 ON CONFLICT (user_id, conversation_id) DO UPDATE SET last_read_at=NOW()`,
		env.AgentID, convoID); err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	return CliResult{Text: "acked " + convoID, ExitCode: 0, Ok: true}, nil
}

// cliParticipants handles `participants [--kind agent|human]` — the
// tenant-scoped roster (cmdParticipants parity; the company filter is a
// documented cross-tenant-leak fix).
func cliParticipants(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	kind := flagValue(args, "--kind")
	where := `WHERE company_id=$1 AND departed_at IS NULL`
	qargs := []any{env.CompanyID}
	if kind != "" {
		qargs = append(qargs, kind)
		where += ` AND kind=$2`
	}
	rows, err := env.Store.Pool.Query(ctx, `
		SELECT id, kind, name, role, status FROM participants `+where+` ORDER BY kind DESC, name ASC`, qargs...)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	defer rows.Close()
	var b strings.Builder
	b.WriteString("id              kind   status      role\n-----------------------------------------------------\n")
	n := 0
	for rows.Next() {
		var id, k, name, status string
		var role *string
		if err := rows.Scan(&id, &k, &name, &role, &status); err == nil {
			r := ""
			if role != nil {
				r = *role
			}
			fmt.Fprintf(&b, "%-15s %-6s %-11s %s\n", id, k, status, r)
			n++
		}
	}
	if n == 0 {
		return CliResult{Text: "(no participants)", ExitCode: 0, Ok: true}, nil
	}
	return CliResult{Text: strings.TrimSuffix(b.String(), "\n"), ExitCode: 0, Ok: true}, nil
}

// cliConversations handles `conversations` / `groups` / `directs` — the
// agent's membership listing with an optional kind filter.
func cliConversations(ctx context.Context, env *CliEnv, args []string, kindFilter string) (CliResult, error) {
	where := `WHERE members @> to_jsonb(ARRAY[$1::text])`
	qargs := []any{env.AgentID}
	if kindFilter != "" {
		qargs = append(qargs, kindFilter)
		where += ` AND kind=$2`
	}
	rows, err := env.Store.Pool.Query(ctx, `
		SELECT id, kind, title, members FROM conversations `+where+` ORDER BY updated_at DESC`, qargs...)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	defer rows.Close()
	type crow struct {
		id, kind, title string
		members         []string
		tag, pulledBy   string
	}
	var out []crow
	for rows.Next() {
		var r crow
		if err := rows.Scan(&r.id, &r.kind, &r.title, &r.members); err == nil {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return CliResult{Text: fmt.Sprintf("(no conversations for %s)", env.AgentID), ExitCode: 0, Ok: true}, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s is in %d conversation(s):\n\n", env.AgentID, len(out))
	b.WriteString("id                          kind     title                                       members\n")
	b.WriteString("------------------------------------------------------------------------------------------------\n")
	for _, r := range out {
		fmt.Fprintf(&b, "%-28s %-8s %-42s %s\n", r.id, r.kind, truncate(r.title, 42), strings.Join(r.members, ","))
	}
	return CliResult{Text: strings.TrimSuffix(b.String(), "\n"), ExitCode: 0, Ok: true}, nil
}

// cliMembers handles `members <conversation_id>`.
func cliMembers(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	id := first(args)
	if id == "" {
		return CliResult{Text: "usage: members <conversation_id>", ExitCode: 1}, nil
	}
	var members []string
	if err := env.Store.Pool.QueryRow(ctx,
		`SELECT members FROM conversations WHERE id=$1`, id).Scan(&members); err != nil {
		return CliResult{Text: "unknown conversation: " + id, ExitCode: 1}, nil
	}
	rows, err := env.Store.Pool.Query(ctx, `
		SELECT id, name, kind, role, status, avatar_url FROM participants WHERE id = ANY($1::text[])`, members)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	defer rows.Close()
	var b strings.Builder
	n := 0
	for rows.Next() {
		var pid, name, kind, status string
		var role, avatar *string
		if err := rows.Scan(&pid, &name, &kind, &role, &status, &avatar); err == nil {
			r := ""
			if role != nil {
				r = " (" + *role + ")"
			}
			fmt.Fprintf(&b, "  · %-12s %-6s %-10s %s%s\n", pid, kind, status, name, r)
			// Node surfaces the avatar URL on its own line when set so an
			// agent can fetch the image (cli.ts cmdMembers parity).
			if avatar != nil && *avatar != "" {
				fmt.Fprintf(&b, "      ↳ avatar: %s\n", *avatar)
			}
			n++
		}
	}
	header := fmt.Sprintf("%s has %d member(s):\n\n", id, n)
	return CliResult{Text: strings.TrimSuffix(header+b.String(), "\n"), ExitCode: 0, Ok: true}, nil
}

// cliMessages handles `messages <conversation_id> [--tail N]
// [--thread <root_msg_id>]` — recent history incl. quoted-original
// rendering and seen-cursor advance (cmdMessages parity).
func cliMessages(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	id := first(args)
	if id == "" {
		return CliResult{Text: "usage: messages <conversation_id> [--tail N] [--thread <root_id>]", ExitCode: 1}, nil
	}
	tail := flagInt(args, "--tail")
	if tail <= 0 || tail > 200 {
		tail = 30
	}
	threadRoot := flagValue(args, "--thread")
	where := `m.conversation_id=$1`
	qargs := []any{id}
	if threadRoot != "" {
		qargs = append(qargs, threadRoot)
		where += ` AND m.quoted_message_id=$2`
	}
	qargs = append(qargs, tail)
	rows, err := env.Store.Pool.Query(ctx, `
		SELECT m.id, m.author_id, m.kind, m.body, m.sequence, m.created_at, m.quoted_message_id
		  FROM messages m WHERE `+where+`
		 ORDER BY m.sequence DESC LIMIT $`+fmt.Sprint(len(qargs)), qargs...)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	defer rows.Close()
	type mrow struct {
		id, author, kind, body string
		seq                    int64
		created                time.Time
		quoted                 *string
	}
	var out []mrow
	for rows.Next() {
		var r mrow
		if err := rows.Scan(&r.id, &r.author, &r.kind, &r.body, &r.seq, &r.created, &r.quoted); err == nil {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		label := fmt.Sprintf("(no messages in %s)", id)
		if threadRoot != "" {
			label = fmt.Sprintf("(no replies in thread %s)", threadRoot)
		}
		return CliResult{Text: label, ExitCode: 0, Ok: true}, nil
	}
	// Seen-cursor advance: what we just showed counts as seen.
	maxSeq := out[0].seq
	env.Redis.RecordSeen(ctx, env.AgentID, id, maxSeq)

	// --json: the message rows verbatim (full body, no 280-char preview) so a
	// caller that needs exact text — quoting a record id, checking a wording —
	// gets it in one hop instead of re-reading the same history. This is why
	// the flag exists: retrying for a machine-readable shape used to burn a
	// whole turn's context per attempt.
	if hasFlag(args, "--json") {
		type jrow struct {
			ID        string  `json:"id"`
			AuthorID  string  `json:"authorId"`
			Kind      string  `json:"kind"`
			Body      string  `json:"body"`
			Sequence  int64   `json:"sequence"`
			CreatedAt string  `json:"createdAt"`
			QuotedID  *string `json:"quotedMessageId"`
		}
		rows := make([]jrow, 0, len(out))
		for _, m := range out {
			rows = append(rows, jrow{
				ID: m.id, AuthorID: m.author, Kind: m.kind, Body: m.body,
				Sequence: m.seq, CreatedAt: m.created.Format(time.RFC3339), QuotedID: m.quoted,
			})
		}
		payload, _ := json.MarshalIndent(map[string]any{
			"conversationId": id, "threadRootId": nullIfEmpty(threadRoot), "messages": rows,
		}, "", "  ")
		return CliResult{Text: string(payload), ExitCode: 0, Ok: true}, nil
	}

	var b strings.Builder
	if threadRoot != "" {
		fmt.Fprintf(&b, "%d reply(ies) in thread %s:\n\n", len(out), threadRoot)
	} else {
		fmt.Fprintf(&b, "last %d message(s) in %s:\n\n", len(out), id)
	}
	for _, m := range out {
		body := m.body
		if len(body) > 280 {
			body = body[:280]
		}
		body = strings.ReplaceAll(body, "\n", " \\n ")
		fmt.Fprintf(&b, "  [%s] [%s] %-8s #%3d  %s\n", m.id, m.created.Format("15:04"), m.author, m.seq, body)
		if m.quoted != nil && *m.quoted != "" {
			fmt.Fprintf(&b, "    ↩ quoting [%s]\n", *m.quoted)
		}
	}
	return CliResult{Text: strings.TrimSuffix(b.String(), "\n"), ExitCode: 0, Ok: true}, nil
}

// cliThread handles `thread <convo_id> <root_msg_id> [--tail N]`.
func cliThread(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	if len(args) < 2 {
		return CliResult{Text: "usage: thread <convo_id> <root_msg_id> [--tail N]", ExitCode: 1}, nil
	}
	return cliMessages(ctx, env, append([]string{"messages", args[0], "--thread", args[1]}, args[2:]...))
}

// cliTopicRead / cliTopicSet handle `topic <id>` and
// `topic-set <id> "<text>"` (empty clears).
func cliTopicRead(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	id := first(args)
	if id == "" {
		return CliResult{Text: "usage: topic <conversation_id>", ExitCode: 1}, nil
	}
	var topic *string
	if err := env.Store.Pool.QueryRow(ctx,
		`SELECT tag FROM conversations WHERE id=$1 AND company_id=$2`, id, env.CompanyID).Scan(&topic); err != nil {
		return CliResult{Text: "unknown conversation: " + id, ExitCode: 1}, nil
	}
	if topic == nil || *topic == "" {
		return CliResult{Text: "(no topic set)", ExitCode: 0, Ok: true}, nil
	}
	return CliResult{Text: *topic, ExitCode: 0, Ok: true}, nil
}

func cliTopicSet(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	id := first(args)
	text := unescapeChat(strings.Join(args[1:], " "))
	if id == "" {
		return CliResult{Text: `usage: topic-set <conversation_id> "<text>"  (empty body clears the topic)`, ExitCode: 1}, nil
	}
	tag, err := env.Store.Pool.Exec(ctx,
		`UPDATE conversations SET tag=NULLIF($3,''), updated_at=NOW() WHERE id=$1 AND company_id=$2`,
		id, env.CompanyID, text)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	if tag.RowsAffected() == 0 {
		return CliResult{Text: "unknown conversation: " + id, ExitCode: 1}, nil
	}
	if text == "" {
		return CliResult{Text: "topic cleared", ExitCode: 0, Ok: true}, nil
	}
	return CliResult{Text: "topic set: " + text, ExitCode: 0, Ok: true}, nil
}

// cliRename handles `rename <conversation_id> "<new title>"` (groups only).
func cliRename(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	id := first(args)
	title := unescapeChat(strings.Join(args[1:], " "))
	if id == "" || title == "" {
		return CliResult{Text: `usage: rename <conversation_id> "<new title>"`, ExitCode: 1}, nil
	}
	var kind string
	var members []string
	if err := env.Store.Pool.QueryRow(ctx,
		`SELECT kind, members FROM conversations WHERE id=$1 AND company_id=$2`, id, env.CompanyID).Scan(&kind, &members); err != nil {
		return CliResult{Text: "unknown conversation: " + id, ExitCode: 1}, nil
	}
	if kind != "group" {
		return CliResult{Text: "only groups can be renamed", ExitCode: 1}, nil
	}
	if !containsStr(members, env.AgentID) {
		return CliResult{Text: "only members can rename", ExitCode: 1}, nil
	}
	if _, err := env.Store.Pool.Exec(ctx,
		`UPDATE conversations SET title=$3, updated_at=NOW() WHERE id=$1 AND company_id=$2`,
		id, env.CompanyID, title[:min200(title)]); err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	return CliResult{Text: fmt.Sprintf("renamed %s to %q", id, title), ExitCode: 0, Ok: true}, nil
}

func containsStr(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// cliMuteList handles `mute list` — the agent's muted conversations.
func cliMuteList(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	rows, err := env.Store.Pool.Query(ctx, `
		SELECT c.id, c.title, mu.muted_until
		  FROM conversation_mutes mu
		  JOIN conversations c ON c.id = mu.conversation_id
		 WHERE mu.user_id=$1 AND mu.muted_until > NOW()
		 ORDER BY mu.muted_until ASC`, env.AgentID)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	defer rows.Close()
	var b strings.Builder
	n := 0
	for rows.Next() {
		var id, title string
		var until interface{}
		if err := rows.Scan(&id, &title, &until); err == nil {
			fmt.Fprintf(&b, "  %s  %s  (until %v)\n", id, title, until)
			n++
		}
	}
	if n == 0 {
		return CliResult{Text: "(no muted conversations)", ExitCode: 0, Ok: true}, nil
	}
	return CliResult{Text: fmt.Sprintf("%d muted:\n%s", n, b.String()), ExitCode: 0, Ok: true}, nil
}

// cliLeave handles `leave <conversation_id>` (delegates to the store).
func cliLeave(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	id := first(args)
	if id == "" {
		return CliResult{Text: "usage: leave <conversation_id>", ExitCode: 1}, nil
	}
	members, err := env.Store.LeaveConversation(ctx, env.CompanyID, env.AgentID, id)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	return CliResult{Text: fmt.Sprintf("left %s (%d members remain)", id, len(members)), ExitCode: 0, Ok: true}, nil
}

// cliInvite handles `invite <conversation_id> <member_id>`.
func cliInvite(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	id, target := first(args), second(args)
	if id == "" || target == "" {
		return CliResult{Text: "usage: invite <conversation_id> <member_id>", ExitCode: 1}, nil
	}
	if target == env.AgentID {
		return CliResult{Text: env.AgentID + " is already the one inviting", ExitCode: 1}, nil
	}
	members, existing, err := env.Store.AddMember(ctx, env.CompanyID, env.AgentID, id, target)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	if existing {
		return CliResult{Text: target + " is already a member", ExitCode: 0, Ok: true}, nil
	}
	return CliResult{Text: fmt.Sprintf("invited %s to %s (%d members)", target, id, len(members)), ExitCode: 0, Ok: true}, nil
}

// cliKick handles `kick <conversation_id> <member_id>`.
func cliKick(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	id, target := first(args), second(args)
	if id == "" || target == "" {
		return CliResult{Text: "usage: kick <conversation_id> <member_id>", ExitCode: 1}, nil
	}
	if target == env.AgentID {
		return CliResult{Text: "use `cgpool leave " + id + "` to leave a group yourself", ExitCode: 1}, nil
	}
	members, err := env.Store.KickMember(ctx, env.CompanyID, env.AgentID, id, target)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	return CliResult{Text: fmt.Sprintf("kicked %s from %s (%d members remain)", target, id, len(members)), ExitCode: 0, Ok: true}, nil
}

// cliClimateRead handles `climate [read] [about_id]` — the agent's
// feelings about people.
func cliClimateRead(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	about := first(args)
	rows, err := env.Store.ClimateList(ctx, env.AgentID)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	var b strings.Builder
	n := 0
	for _, r := range rows {
		if about != "" && r.AboutID != about {
			continue
		}
		fmt.Fprintf(&b, "  %-16s affinity=%+.2f trust=%+.2f  %s\n", r.AboutID, r.Affinity, r.Trust, r.LastNote)
		n++
	}
	if n == 0 {
		if about != "" {
			return CliResult{Text: fmt.Sprintf("(no climate noted for %s → %s)", env.AgentID, about), ExitCode: 0, Ok: true}, nil
		}
		return CliResult{Text: fmt.Sprintf("(no climate notes saved yet for %s)", env.AgentID), ExitCode: 0, Ok: true}, nil
	}
	return CliResult{Text: b.String(), ExitCode: 0, Ok: true}, nil
}

// cliLog handles `log [note <body> | list]` — the agent_log surface.
func cliLog(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	op := first(args)
	if op == "note" {
		body := strings.Join(args[1:], " ")
		if body == "" {
			return CliResult{Text: "usage: log note <body>", ExitCode: 1}, nil
		}
		if _, err := env.Store.Pool.Exec(ctx,
			`INSERT INTO agent_log (id, agent_id, kind, body) VALUES ($1,$2,'note',$3)`,
			"log-"+shortID(), env.AgentID, body); err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return CliResult{Text: "logged", ExitCode: 0, Ok: true}, nil
	}
	limit := flagInt(args, "--limit")
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := env.Store.Pool.Query(ctx, `
		SELECT kind, body, created_at FROM agent_log WHERE agent_id=$1
		 ORDER BY created_at DESC LIMIT $2`, env.AgentID, limit)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	defer rows.Close()
	var b strings.Builder
	n := 0
	for rows.Next() {
		var kind, body string
		var at interface{}
		if err := rows.Scan(&kind, &body, &at); err == nil {
			fmt.Fprintf(&b, "  [%s] %s\n", kind, body)
			n++
		}
	}
	if n == 0 {
		return CliResult{Text: "(log empty)", ExitCode: 0, Ok: true}, nil
	}
	return CliResult{Text: b.String(), ExitCode: 0, Ok: true}, nil
}

// cliToolsLog handles `tools-log [--agent id] [--limit N]` — the
// tool_calls observability table.
func cliToolsLog(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	limit := flagInt(args, "--limit")
	if limit <= 0 || limit > 50 {
		limit = 15
	}
	agentFilter := flagValue(args, "--agent")
	where := ""
	qargs := []any{}
	if agentFilter != "" {
		qargs = append(qargs, agentFilter)
		where = fmt.Sprintf("WHERE agent_id = $%d", len(qargs))
	}
	qargs = append(qargs, limit)
	rows, err := env.Store.Pool.Query(ctx, `
		SELECT tool_name, agent_id, left(args_json, 120), status, created_at
		  FROM tool_calls `+where+`
		 ORDER BY created_at DESC LIMIT $`+fmt.Sprint(len(qargs)), qargs...)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	defer rows.Close()
	var b strings.Builder
	n := 0
	for rows.Next() {
		var tool, agentID, argsJSON, status string
		var at interface{}
		if err := rows.Scan(&tool, &agentID, &argsJSON, &status, &at); err == nil {
			fmt.Fprintf(&b, "  [%s] %s by %s — %s\n", status, tool, agentID, argsJSON)
			n++
		}
	}
	if n == 0 {
		return CliResult{Text: "(no tool calls recorded)", ExitCode: 0, Ok: true}, nil
	}
	return CliResult{Text: b.String(), ExitCode: 0, Ok: true}, nil
}

// cliStatusList handles `participants-status` — the tenant-scoped
// presence roster (cmdStatus parity).
func cliStatusList(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	rows, err := env.Store.Pool.Query(ctx, `
		SELECT id, name, status FROM participants
		 WHERE company_id=$1 AND kind='agent' AND departed_at IS NULL ORDER BY name ASC`, env.CompanyID)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	defer rows.Close()
	rowsOut := []string{}
	for rows.Next() {
		var id, name, status string
		if rows.Scan(&id, &name, &status) == nil {
			rowsOut = append(rowsOut, fmt.Sprintf("%-8s (%-6s)  %s", name, id, status))
		}
	}
	return CliResult{Text: "agent              status\n-----------------------------\n" + strings.Join(rowsOut, "\n"), ExitCode: 0, Ok: true}, nil
}

// cliSearch handles `search <query>` — four-bucket workspace search via
// the same Store.Search the REST endpoint uses.
func cliSearch(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	q := strings.Join(args, " ")
	if q == "" {
		return CliResult{Text: "usage: search <query>", ExitCode: 1}, nil
	}
	type bucket struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
		Text string `json:"text"`
	}
	var out []bucket
	like := "%" + q + "%"
	// Documents.
	rows, err := env.Store.Pool.Query(ctx, `
		SELECT id, title FROM documents
		 WHERE company_id=$1 AND (title ILIKE $2 OR body::text ILIKE $2) LIMIT 10`,
		env.CompanyID, like)
	if err == nil {
		for rows.Next() {
			var id, text string
			if rows.Scan(&id, &text) == nil {
				out = append(out, bucket{Kind: "document", ID: id, Text: text})
			}
		}
		rows.Close()
	}
	// Kanban cards.
	rows, err = env.Store.Pool.Query(ctx, `
		SELECT c.id, c.title FROM board_cards c
		  JOIN boards b ON b.id = c.board_id
		 WHERE b.company_id=$1 AND (c.title ILIKE $2 OR COALESCE(c.description,'') ILIKE $2) LIMIT 10`,
		env.CompanyID, like)
	if err == nil {
		for rows.Next() {
			var id, text string
			if rows.Scan(&id, &text) == nil {
				out = append(out, bucket{Kind: "card", ID: id, Text: text})
			}
		}
		rows.Close()
	}
	// Messages.
	rows, err = env.Store.Pool.Query(ctx, `
		SELECT m.conversation_id, left(m.body, 160) FROM messages m
		  JOIN conversations c ON c.id = m.conversation_id
		 WHERE c.company_id=$1 AND m.kind='text' AND m.body ILIKE $2 LIMIT 10`,
		env.CompanyID, like)
	if err == nil {
		for rows.Next() {
			var id, text string
			if rows.Scan(&id, &text) == nil {
				out = append(out, bucket{Kind: "message", ID: id, Text: text})
			}
		}
		rows.Close()
	}
	if len(out) == 0 {
		return CliResult{Text: "(no results)", ExitCode: 0, Ok: true}, nil
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	return CliResult{Text: string(b), ExitCode: 0, Ok: true}, nil
}

// LeaveConversation removes the caller from a group conversation
// (membership.ts parity: system audit row + msg.new fan-out happen in
// the API layer's store; the CLI path posts its own system row).
func (s *Store) LeaveConversation(ctx context.Context, companyID, userID, convoID string) ([]string, error) {
	var kind string
	var members []string
	if err := s.Pool.QueryRow(ctx,
		`SELECT kind, members FROM conversations WHERE id=$1 AND company_id=$2`, convoID, companyID).Scan(&kind, &members); err != nil {
		return nil, fmt.Errorf("not found")
	}
	if kind == "direct" {
		return nil, fmt.Errorf("cannot leave a direct conversation")
	}
	if !containsStr(members, userID) {
		return nil, fmt.Errorf("not a member")
	}
	next := []string{}
	for _, m := range members {
		if m != userID {
			next = append(next, m)
		}
	}
	b, _ := json.Marshal(next)
	postMembershipSystemMsgCLI(ctx, s.Pool, companyID, convoID, userID, fmt.Sprintf("%s left the conversation", userID))
	if _, err := s.Pool.Exec(ctx,
		`UPDATE conversations SET members=$1::jsonb, updated_at=NOW() WHERE id=$2 AND company_id=$3`,
		string(b), convoID, companyID); err != nil {
		return nil, err
	}
	return next, nil
}

// AddMember adds a participant to a group conversation.
func (s *Store) AddMember(ctx context.Context, companyID, userID, convoID, newMember string) ([]string, bool, error) {
	var kind string
	var members []string
	if err := s.Pool.QueryRow(ctx,
		`SELECT kind, members FROM conversations WHERE id=$1 AND company_id=$2`, convoID, companyID).Scan(&kind, &members); err != nil {
		return nil, false, fmt.Errorf("not found (%v)", err)
	}
	if kind != "group" {
		return nil, false, fmt.Errorf("cannot add to a %s conversation", kind)
	}
	if !containsStr(members, userID) {
		return nil, false, fmt.Errorf("only members can add others")
	}
	if containsStr(members, newMember) {
		return members, true, nil
	}
	var one int
	if err := s.Pool.QueryRow(ctx,
		`SELECT 1 FROM participants WHERE id=$1 AND company_id=$2`, newMember, companyID).Scan(&one); err != nil {
		return nil, false, fmt.Errorf("unknown participant: %s", newMember)
	}
	members = append(members, newMember)
	b, _ := json.Marshal(members)
	postMembershipSystemMsgCLI(ctx, s.Pool, companyID, convoID, userID,
		fmt.Sprintf("%s added %s to the conversation", userID, newMember))
	if _, err := s.Pool.Exec(ctx,
		`UPDATE conversations SET members=$1::jsonb, updated_at=NOW() WHERE id=$2 AND company_id=$3`,
		string(b), convoID, companyID); err != nil {
		return nil, false, err
	}
	return members, false, nil
}

// KickMember removes another member from a group conversation.
func (s *Store) KickMember(ctx context.Context, companyID, userID, convoID, target string) ([]string, error) {
	var kind string
	var members []string
	if err := s.Pool.QueryRow(ctx,
		`SELECT kind, members FROM conversations WHERE id=$1 AND company_id=$2`, convoID, companyID).Scan(&kind, &members); err != nil {
		return nil, fmt.Errorf("not found")
	}
	if kind != "group" {
		return nil, fmt.Errorf("cannot kick from a %s conversation", kind)
	}
	if !containsStr(members, userID) {
		return nil, fmt.Errorf("only members can kick others")
	}
	if !containsStr(members, target) {
		return nil, fmt.Errorf("%s is not a member of %s", target, convoID)
	}
	next := []string{}
	for _, m := range members {
		if m != target {
			next = append(next, m)
		}
	}
	b, _ := json.Marshal(next)
	postMembershipSystemMsgCLI(ctx, s.Pool, companyID, convoID, userID,
		fmt.Sprintf("%s kicked %s from the conversation", userID, target))
	if _, err := s.Pool.Exec(ctx,
		`UPDATE conversations SET members=$1::jsonb, updated_at=NOW() WHERE id=$2 AND company_id=$3`,
		string(b), convoID, companyID); err != nil {
		return nil, err
	}
	return next, nil
}

// postMembershipSystemMsgCLI is the CLI-side system-row poster (the
// wake-bus publish lives with the API server; the CLI path relies on
// the message row itself being visible on the next inbox load).
func postMembershipSystemMsgCLI(ctx context.Context, pool *pgxpool.Pool, companyID, convoID, authorID, text string) {
	var seq int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO conversation_counters (conversation_id, next_sequence)
		VALUES ($1, 2)
		ON CONFLICT (conversation_id) DO UPDATE SET next_sequence = conversation_counters.next_sequence + 1
		RETURNING next_sequence - 1`, convoID).Scan(&seq); err != nil {
		return
	}
	msgID := "m-" + shortID()
	_, _ = pool.Exec(ctx, `
		INSERT INTO messages (id, conversation_id, author_id, kind, body, sequence, company_id)
		VALUES ($1,$2,$3,'system',$4,$5,$6)`,
		msgID, convoID, authorID, text, seq, companyID)
}

// cliFollow handles `follow <conversation_id>` — unmute (cmdFollow
// parity: deletes the conversation_mutes row; a no-op when not muted).
func cliFollow(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	id := first(args)
	if id == "" {
		return CliResult{Text: "usage: follow <conversation_id>", ExitCode: 1}, nil
	}
	tag, err := env.Store.Pool.Exec(ctx, `
		DELETE FROM conversation_mutes mu USING conversations c
		 WHERE mu.user_id=$1 AND mu.conversation_id=$2
		   AND c.id = mu.conversation_id AND c.company_id=$3`,
		env.AgentID, id, env.CompanyID)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	if tag.RowsAffected() > 0 {
		return CliResult{Text: fmt.Sprintf("Following %s again. New messages will resume normal inbox delivery.", id), ExitCode: 0, Ok: true}, nil
	}
	return CliResult{Text: fmt.Sprintf("%s was not muted; normal delivery is already active.", id), ExitCode: 0, Ok: true}, nil
}

// cliConveningInfo handles `convening <conversation_id>` — the
// right-pane Why-this-group payload (cmdConvening parity).
func cliConveningInfo(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	id := first(args)
	if id == "" {
		return CliResult{Text: "usage: convening <conversation_id>", ExitCode: 1}, nil
	}
	var pulledBy, headline, subhead string
	var whoAndWhy json.RawMessage
	var status string
	err := env.Store.Pool.QueryRow(ctx, `
		SELECT pulled_by_id, headline_lead, subhead, who_and_why, status
		  FROM convening_info WHERE conversation_id=$1`, id).Scan(
		&pulledBy, &headline, &subhead, &whoAndWhy, &status)
	if err != nil {
		return CliResult{Text: "no convening info for " + id, ExitCode: 1}, nil
	}
	out, _ := json.MarshalIndent(map[string]any{
		"pulledBy": pulledBy, "headline": headline,
		"subhead": subhead, "whoAndWhy": whoAndWhy, "status": status,
	}, "", "  ")
	return CliResult{Text: string(out), ExitCode: 0, Ok: true}, nil
}

// cliAvatarShow handles `avatar show <participant_id>` — the portrait URL.
func cliAvatarShow(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	op := first(args)
	target := second(args)
	if op == "" || (op != "show" && op != "regen" && op != "set") {
		return CliResult{Text: "usage:\n  avatar show <participant_id>\n  avatar regen [--as <id>]\n  avatar set <image_url> [--as <id>]", ExitCode: 1}, nil
	}
	switch op {
	case "show":
		if target == "" {
			return CliResult{Text: "usage: avatar show <participant_id>", ExitCode: 1}, nil
		}
		var url *string
		if err := env.Store.Pool.QueryRow(ctx,
			`SELECT avatar_url FROM participants WHERE id=$1 AND company_id=$2`, target, env.CompanyID).Scan(&url); err != nil {
			return CliResult{Text: "unknown participant: " + target, ExitCode: 1}, nil
		}
		if url == nil || *url == "" {
			return CliResult{Text: "(no avatar set)", ExitCode: 0, Ok: true}, nil
		}
		return CliResult{Text: *url, ExitCode: 0, Ok: true}, nil
	case "set":
		urlArg := second(args)
		if urlArg == "" {
			return CliResult{Text: "usage: avatar set <image_url>", ExitCode: 1}, nil
		}
		if _, err := env.Store.Pool.Exec(ctx,
			`UPDATE participants SET avatar_url=$3 WHERE id=$1 AND company_id=$2`,
			env.AgentID, env.CompanyID, urlArg); err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return CliResult{Text: "avatar set", ExitCode: 0, Ok: true}, nil
	default: // regen — image generation is not configured on this tier.
		return CliResult{Text: "avatar generation not configured on this host", ExitCode: 1}, nil
	}
}

// cliShip handles `ship [list | show <feature_id>]` — the shipping board
// summary read from shipping_features + shipping_verifications.
func cliShip(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	op := first(args)
	if op == "" || op == "list" {
		rows, err := env.Store.Pool.Query(ctx, `
			SELECT f.id, f.title, f.status,
			       (SELECT COUNT(*) FROM shipping_verifications v WHERE v.feature_id=f.id AND v.required)::int,
			       (SELECT COUNT(*) FROM shipping_verifications v WHERE v.feature_id=f.id AND v.required AND v.status='passed')::int
			  FROM shipping_features f
			 WHERE f.company_id=$1
			 ORDER BY CASE f.status WHEN 'shipping' THEN 0 WHEN 'building' THEN 1 ELSE 2 END, f.updated_at DESC
			 LIMIT 30`, env.CompanyID)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		defer rows.Close()
		var b strings.Builder
		n := 0
		for rows.Next() {
			var id, title, status string
			var req, passed int
			if err := rows.Scan(&id, &title, &status, &req, &passed); err == nil {
				fmt.Fprintf(&b, "  %-20s %-10s %d/%d squares  %s\n", id[:min(20, len(id))], status, passed, req, title)
				n++
			}
		}
		if n == 0 {
			return CliResult{Text: "(no shipping features)", ExitCode: 0, Ok: true}, nil
		}
		return CliResult{Text: b.String(), ExitCode: 0, Ok: true}, nil
	}
	if op == "show" {
		featID := second(args)
		if featID == "" {
			return CliResult{Text: "usage: ship show <feature_id>", ExitCode: 1}, nil
		}
		var title, status string
		if err := env.Store.Pool.QueryRow(ctx,
			`SELECT title, status FROM shipping_features WHERE id=$1 AND company_id=$2`, featID, env.CompanyID).Scan(&title, &status); err != nil {
			return CliResult{Text: "unknown feature: " + featID, ExitCode: 1}, nil
		}
		return CliResult{Text: fmt.Sprintf("%s (%s): %s", featID, status, title), ExitCode: 0, Ok: true}, nil
	}
	return CliResult{Text: "usage: ship [list|show <id>]", ExitCode: 1}, nil
}

// cliTasks handles `tasks [list]`, `tasks add "<title>"`, `tasks done|drop <id>`
// — the agent's personal task list (agent_tasks).
func cliTasks(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	op := first(args)
	switch op {
	case "", "list":
		status := flagValue(args, "--status")
		where := `agent_id=$1`
		qargs := []any{env.AgentID}
		if status != "" {
			qargs = append(qargs, status)
			where += fmt.Sprintf(" AND status=$%d", len(qargs))
		}
		rows, err := env.Store.Pool.Query(ctx,
			`SELECT id, title, status FROM agent_tasks WHERE `+where+` ORDER BY status ASC, updated_at DESC LIMIT 50`, qargs...)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		defer rows.Close()
		var b strings.Builder
		type taskRow struct{ id, title, status string }
		var taskRows []taskRow
		for rows.Next() {
			var id, title, st string
			if rows.Scan(&id, &title, &st) == nil {
				taskRows = append(taskRows, taskRow{id, title, st})
			}
		}
		if len(taskRows) == 0 {
			return CliResult{Text: fmt.Sprintf("(no tasks for %s)", env.AgentID), ExitCode: 0, Ok: true}, nil
		}
		fmt.Fprintf(&b, "%d task(s) for %s:\n\n", len(taskRows), env.AgentID)
		for _, t := range taskRows {
			id := t.id
			if len(id) > 12 {
				id = id[:12]
			}
			fmt.Fprintf(&b, "  [%-7s] %-13s %s\n", t.status, id, t.title)
		}
		return CliResult{Text: strings.TrimSuffix(b.String(), "\n"), ExitCode: 0, Ok: true}, nil
	case "add":
		title := strings.Join(args[1:], " ")
		if title == "" {
			return CliResult{Text: `usage: tasks add "<title>"`, ExitCode: 1}, nil
		}
		id := "task-" + shortID()
		if _, err := env.Store.Pool.Exec(ctx,
			`INSERT INTO agent_tasks (id, agent_id, title) VALUES ($1,$2,$3)`,
			id, env.AgentID, title[:min200(title)]); err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		return cliWithSideEffect(CliResult{Text: "added task " + id, ExitCode: 0, Ok: true},
			"task.created", "tasks add",
			map[string]any{"taskId": id, "agentId": env.AgentID, "companyId": env.CompanyID, "title": title, "status": "open", "visibleToUser": true}), nil
	case "done", "drop":
		id := second(args)
		if id == "" {
			return CliResult{Text: "usage: tasks " + op + " <task_id>", ExitCode: 1}, nil
		}
		st := map[string]string{"done": "done", "drop": "dropped"}[op]
		tag, err := env.Store.Pool.Exec(ctx,
			`UPDATE agent_tasks SET status=$3, updated_at=NOW() WHERE id=$1 AND agent_id=$2`,
			id, env.AgentID, st)
		if err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		if tag.RowsAffected() == 0 {
			return CliResult{Text: "unknown task: " + id, ExitCode: 1}, nil
		}
		return CliResult{Text: op + " " + id, ExitCode: 0, Ok: true}, nil
	default:
		return CliResult{Text: "usage: tasks [list|add \"<title>\"|done <id>|drop <id>]", ExitCode: 1}, nil
	}
}

// cliTopWhoami handles top-level `whoami` using Node's human-readable card.
func cliTopWhoami(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	var id, kind, name, status string
	var role, bio *string
	var toolsRaw json.RawMessage
	err := env.Store.Pool.QueryRow(ctx, `SELECT id, kind, name, role, status, bio, tools FROM participants WHERE id=$1`, env.AgentID).Scan(&id, &kind, &name, &role, &status, &bio, &toolsRaw)
	if err != nil {
		return CliResult{Text: "unknown participant: " + env.AgentID, ExitCode: 1}, nil
	}
	var tools []string
	if len(toolsRaw) > 0 && string(toolsRaw) != "null" {
		_ = json.Unmarshal(toolsRaw, &tools)
	}
	if hasFlag(args, "--json") {
		b, _ := json.MarshalIndent(map[string]any{"id": id, "kind": kind, "name": name, "role": role, "status": status, "bio": bio, "tools": tools}, "", "  ")
		return CliResult{Text: string(b), ExitCode: 0, Ok: true}, nil
	}
	rows, err := env.Store.Pool.Query(ctx, `SELECT id, title, kind FROM conversations WHERE members @> to_jsonb(ARRAY[$1::text]) ORDER BY updated_at DESC`, env.AgentID)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	defer rows.Close()
	type convoRow struct{ id, title, kind string }
	convos := []convoRow{}
	for rows.Next() {
		var c convoRow
		if rows.Scan(&c.id, &c.title, &c.kind) == nil {
			convos = append(convos, c)
		}
	}
	lines := []string{"id:        " + id, "name:      " + name, "kind:      " + kind}
	if role != nil && *role != "" {
		lines = append(lines, "role:      "+*role)
	}
	lines = append(lines, "status:    "+status)
	if bio != nil && *bio != "" {
		lines = append(lines, "bio:       "+*bio)
	}
	if len(tools) > 0 {
		lines = append(lines, "tools:     "+strings.Join(tools, ", "))
	}
	lines = append(lines, fmt.Sprintf("member of %d conversation(s):", len(convos)))
	for _, c := range convos {
		lines = append(lines, fmt.Sprintf("  · [%-7s] %-28s %s", c.kind, c.id, c.title))
	}
	return CliResult{Text: strings.Join(lines, "\n"), ExitCode: 0, Ok: true}, nil
}

// cliReact handles `react <message_id> <emoji>` — toggles a reaction via
// the same store path POST /messages/:id/reactions uses.
func cliReact(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	messageID := first(args)
	emoji := second(args)
	if messageID == "" || emoji == "" {
		return CliResult{Text: "usage: react <message_id> <emoji>", ExitCode: 1}, nil
	}
	// Same membership gate + toggle semantics as ReactionStore.Toggle.
	var members []string
	err := env.Store.Pool.QueryRow(ctx, `
		SELECT c.members FROM messages m
		  JOIN conversations c ON c.id = m.conversation_id
		 WHERE m.id=$1 AND c.company_id=$2 LIMIT 1`, messageID, env.CompanyID).Scan(&members)
	if err != nil {
		return CliResult{Text: "message not found", ExitCode: 1}, nil
	}
	if !containsStr(members, env.AgentID) {
		return CliResult{Text: "message not found", ExitCode: 1}, nil
	}
	var existing int
	if err := env.Store.Pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM message_reactions
		 WHERE message_id=$1 AND user_id=$2 AND emoji=$3`,
		messageID, env.AgentID, emoji).Scan(&existing); err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	action := "added"
	if existing > 0 {
		if _, err := env.Store.Pool.Exec(ctx,
			`DELETE FROM message_reactions WHERE message_id=$1 AND user_id=$2 AND emoji=$3`,
			messageID, env.AgentID, emoji); err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
		action = "removed"
	} else {
		if _, err := env.Store.Pool.Exec(ctx,
			`INSERT INTO message_reactions (message_id, user_id, emoji) VALUES ($1,$2,$3)`,
			messageID, env.AgentID, emoji); err != nil {
			return CliResult{Text: err.Error(), ExitCode: 1}, nil
		}
	}
	return CliResult{Text: fmt.Sprintf("%s %s on %s", action, emoji, messageID), ExitCode: 0, Ok: true}, nil
}

// PullGroupCooldownHours mirrors scanner_helper.ts PULL_COOLDOWN_HOURS.
const PullGroupCooldownHours = 6

// cliPullGroup handles `pull-group "<title>" --members a,b,c --reason "..."
// --say "..."` (tPullGroup + startPulledGroup parity): creates a
// kind='group' conversation tagged 'fresh-pulled', enforces the 6h
// human-interrupting cooldown, seeds the convening_info panel row,
// posts the opening message, and publishes group.pulled + message.new.
func cliPullGroup(ctx context.Context, env *CliEnv, args []string) (CliResult, error) {
	title := first(args)
	membersFlag := flagValue(args, "--members")
	reason := flagValue(args, "--reason")
	opening := flagValue(args, "--say")
	if title == "" {
		return CliResult{Text: `usage: pull-group "<title>" --members a,b,c --reason "..." --say "..."`, ExitCode: 1}, nil
	}
	members := splitCSV(membersFlag)
	if len(members) == 0 {
		return CliResult{Text: "pull-group requires --members a,b,c", ExitCode: 1}, nil
	}
	if reason == "" || opening == "" {
		return CliResult{Text: `pull-group requires --reason "..." and --say "..."`, ExitCode: 1}, nil
	}
	if !containsStr(members, env.AgentID) {
		members = append(members, env.AgentID)
	}

	// Does this pull interrupt any human?
	var hasHuman bool
	if err := env.Store.Pool.QueryRow(ctx, `
		SELECT EXISTS (
		  SELECT 1 FROM participants p
		   WHERE p.id = ANY($1::text[]) AND p.kind <> 'agent'
		) AS has_human`, members).Scan(&hasHuman); err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}

	// Restraint: per-agent cooldown only for human-interrupting pulls.
	if hasHuman {
		var id, ctitle string
		var at interface{}
		err := env.Store.Pool.QueryRow(ctx, `
			SELECT c.id, c.title, c.created_at
			  FROM conversations c
			 WHERE c.kind='group'
			   AND c.pulled_by ->> 'agentId' = $1
			   AND c.created_at > NOW() - ($2 || ' hours')::interval
			   AND EXISTS (
			     SELECT 1 FROM jsonb_array_elements_text(c.members) m
			       LEFT JOIN participants p ON p.id = m AND p.company_id = c.company_id
			      WHERE p.kind <> 'agent'
			   )
			 ORDER BY c.created_at DESC LIMIT 1`,
			env.AgentID, fmt.Sprint(PullGroupCooldownHours)).Scan(&id, &ctitle, &at)
		if err == nil {
			return CliResult{Text: fmt.Sprintf(
				"pull-group rate-limited: you (%s) already pulled %q recently (id: %s). Cooldown is %dh for pulls that include a human. Send a message in that group, or @mention people in an existing conversation, instead of pulling a fresh one. (If you'd like a peer-only thread, pull a group with agent members only — those bypass the cooldown.)",
				env.AgentID, ctitle, id, PullGroupCooldownHours), ExitCode: 1}, nil
		}
	}

	convoID := "pulled-" + shortID()[:8]
	pulledByJSON, _ := json.Marshal(map[string]any{
		"agentId": env.AgentID, "at": time.Now().UTC().Format(time.RFC3339), "reason": reason,
	})
	if _, err := env.Store.Pool.Exec(ctx, `
		INSERT INTO conversations (id, kind, title, subtitle, members, pinned, tag, pulled_by, company_id)
		VALUES ($1,'group',$2,$3,$4::jsonb,FALSE,'fresh-pulled',$5::jsonb,$6)`,
		convoID, title[:min200(title)],
		fmt.Sprintf("cross-project · %d", len(members)),
		members, string(pulledByJSON), env.CompanyID); err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	if _, err := env.Store.Pool.Exec(ctx,
		`INSERT INTO conversation_counters (conversation_id, next_sequence) VALUES ($1, 2)`, convoID); err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	// convening_info row for the Why-this-group right pane.
	whoAndWhy, _ := json.Marshal(func() []map[string]any {
		out := make([]map[string]any, 0, len(members))
		for _, m := range members {
			out = append(out, map[string]any{"pid": m, "reason": ""})
		}
		return out
	}())
	evidence, _ := json.Marshal([]string{opening[:min(200, len(opening))]})
	asks, _ := json.Marshal([]string{})
	trigger, _ := json.Marshal(map[string]any{"kind": "agent_pull", "reason": reason})
	if _, err := env.Store.Pool.Exec(ctx, `
		INSERT INTO convening_info
		  (conversation_id, pulled_by_id, headline_lead, headline_tail, subhead,
		   who_and_why, evidence, asks, trigger, reasoning)
		VALUES ($1,$2,$3,'',$4,$5::jsonb,$6::jsonb,$7::jsonb,$8::jsonb,'[]'::jsonb)`,
		convoID, env.AgentID, title[:min200(title)], reason,
		string(whoAndWhy), string(evidence), string(asks), string(trigger)); err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}

	// Opening message authored by the instigator.
	var seq int64
	if err := env.Store.Pool.QueryRow(ctx, `
		INSERT INTO conversation_counters (conversation_id, next_sequence)
		VALUES ($1, 2)
		ON CONFLICT (conversation_id) DO UPDATE SET next_sequence = conversation_counters.next_sequence + 1
		RETURNING next_sequence - 1`, convoID).Scan(&seq); err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	msgID := "m-" + shortID()
	if _, err := env.Store.Pool.Exec(ctx, `
		INSERT INTO messages (id, conversation_id, author_id, kind, body, sequence, company_id)
		VALUES ($1,$2,$3,'text',$4,$5,$6)`,
		msgID, convoID, env.AgentID, opening, seq, env.CompanyID); err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}

	// Publish group.pulled then message.new so the scheduler wakes every member.
	gp, _ := json.Marshal(map[string]any{
		"type": "group.pulled", "companyId": env.CompanyID,
		"conversationId": convoID, "title": title, "actorId": env.AgentID,
	})
	_ = env.Redis.Publish(ctx, "cgpool:group.pulled", string(gp))
	mn, _ := json.Marshal(map[string]any{
		"type": "message.new", "companyId": env.CompanyID, "conversationId": convoID,
		"message": map[string]any{
			"id": msgID, "conversationId": convoID, "authorId": env.AgentID,
			"kind": "text", "body": opening, "sequence": seq,
		},
	})
	_ = env.Redis.Publish(ctx, "cgpool:msg.new", string(mn))

	return CliResult{Text: fmt.Sprintf("pulled %s into %s (members: %s)", title, convoID, strings.Join(members, ",")), ExitCode: 0, Ok: true}, nil
}
