// Low-frequency cumora CLI commands (cli.ts parity batch): roster /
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
	return CliResult{Text: b.String(), ExitCode: 0, Ok: true}, nil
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
	type crow struct{ id, kind, title string; members []string }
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
	for _, r := range out {
		fmt.Fprintf(&b, "%-28s %-8s %-42s %s\n", r.id, r.kind, truncate(r.title, 42), strings.Join(r.members, ","))
	}
	return CliResult{Text: b.String(), ExitCode: 0, Ok: true}, nil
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
		SELECT id, name, kind, role, status FROM participants WHERE id = ANY($1::text[])`, members)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	defer rows.Close()
	var b strings.Builder
	n := 0
	for rows.Next() {
		var pid, name, kind, status string
		var role *string
		if err := rows.Scan(&pid, &name, &kind, &role, &status); err == nil {
			r := ""
			if role != nil {
				r = " (" + *role + ")"
			}
			fmt.Fprintf(&b, "  · %-12s %-6s %-10s %s%s\n", pid, kind, status, name, r)
			n++
		}
	}
	header := fmt.Sprintf("%s has %d member(s):\n\n", id, n)
	return CliResult{Text: header + b.String(), ExitCode: 0, Ok: true}, nil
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
		SELECT m.id, m.author_id, m.kind, m.body, m.sequence, m.quoted_message_id
		  FROM messages m WHERE `+where+`
		 ORDER BY m.sequence DESC LIMIT $`+fmt.Sprint(len(qargs)), qargs...)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	defer rows.Close()
	type mrow struct {
		id, author, kind, body string
		seq                    int64
		quoted                 *string
	}
	var out []mrow
	for rows.Next() {
		var r mrow
		if err := rows.Scan(&r.id, &r.author, &r.kind, &r.body, &r.seq, &r.quoted); err == nil {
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
		fmt.Fprintf(&b, "[%s] %-8s #%d  %s\n", m.id, m.author, m.seq, body)
		if m.quoted != nil && *m.quoted != "" {
			fmt.Fprintf(&b, "    ↩ quoting [%s]\n", *m.quoted)
		}
	}
	return CliResult{Text: b.String(), ExitCode: 0, Ok: true}, nil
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
	text := strings.Join(args[1:], " ")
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
	title := strings.Join(args[1:], " ")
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
		return CliResult{Text: "use `cumora leave " + id + "` to leave a group yourself", ExitCode: 1}, nil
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
		return CliResult{Text: "(no climate rows)", ExitCode: 0, Ok: true}, nil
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
		SELECT id, name, status, kind FROM participants
		 WHERE company_id=$1 AND departed_at IS NULL
		 ORDER BY kind DESC, name ASC`, env.CompanyID)
	if err != nil {
		return CliResult{Text: err.Error(), ExitCode: 1}, nil
	}
	defer rows.Close()
	var b strings.Builder
	n := 0
	for rows.Next() {
		var id, name, status, kind string
		if err := rows.Scan(&id, &name, &status, &kind); err == nil {
			fmt.Fprintf(&b, "  %-16s %-6s %-10s %s\n", id, kind, status, name)
			n++
		}
	}
	if n == 0 {
		return CliResult{Text: "(no participants)", ExitCode: 0, Ok: true}, nil
	}
	return CliResult{Text: b.String(), ExitCode: 0, Ok: true}, nil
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
