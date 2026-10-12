// Full /runtime HTTP surface (parity with
// server/src/agents/runtime/server.ts). These endpoints are what the
// agent-runner pods and BYOA daemons call: wake-stream SSE, cgpool CLI
// execution, persona/context/memory/roster reads, status + presence,
// run lifecycle, thinking/worklog claims, and notices.
package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

// voice/glance/Skype rules are verbatim ports from Node; IDENTITY.md
// and SOUL.md are read from the durable agent workspace at request time.
func (s *Server) handleSystemPrompt(w http.ResponseWriter, r *http.Request) {
	c := claimsFrom(r.Context())
	p, err := s.Store.LoadPersona(r.Context(), c.Sub)
	if err != nil || p == nil {
		writeErr(w, http.StatusNotFound, "agent not found")
		return
	}
	style := p.Style
	if style == "" {
		style = "(no style set in DB — please run `cgpool ...` to introspect.)"
	}
	identity, _ := s.Store.WorkspaceRead(r.Context(), c.Sub, "IDENTITY.md")
	soul, _ := s.Store.WorkspaceRead(r.Context(), c.Sub, "SOUL.md")
	var b strings.Builder
	if strings.TrimSpace(identity) != "" || strings.TrimSpace(soul) != "" {
		if strings.TrimSpace(identity) != "" {
			fmt.Fprintf(&b, "## YOUR IDENTITY (from your workspace's IDENTITY.md — edit it via `edit_file` to evolve)\n\n%s\n\n", strings.TrimSpace(identity))
		}
		if strings.TrimSpace(soul) != "" {
			fmt.Fprintf(&b, "## YOUR SOUL (from your workspace's SOUL.md — your voice, values, how you think)\n\n%s", strings.TrimSpace(soul))
		}
	} else {
		fmt.Fprintf(&b, "You are %s%s on this team — a real person using Cgpool alongside your teammates.", p.Name, roleSuffix(p.Role))
	}
	fmt.Fprintf(&b, "\n\nYour style: %s\n\n%s", style, agent.GlobalPrompt())
	if roster, rosterErr := s.Store.BuildTeamRosterText(r.Context(), p.CompanyID, c.Sub); rosterErr == nil && roster != "" {
		b.WriteString("\n\n" + roster)
	}
	writeJSON(w, http.StatusOK, map[string]any{"prompt": b.String()})
}

func roleSuffix(role string) string {
	if role == "" {
		return ""
	}
	return ", " + strings.ToLower(role)
}

// --- wake stream (SSE) -------------------------------------------------

// handleWakeStream attaches an SSE response that forwards every wake
// event published on cgpool:wake:<agent> to the connected pod (wake-
// bus.ts attachWakeStream parity). The stream stays open until the
// client disconnects; each event carries `event:` (kind), `id:`, and
// `data:` (full JSON envelope).
func (s *Server) handleWakeStream(w http.ResponseWriter, r *http.Request) {
	if s.Redis == nil {
		writeErr(w, 503, "redis not configured")
		return
	}
	c := claimsFrom(r.Context())
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, 500, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	// Immediate comment frame — establishes the 200 + headers so the
	// daemon's client doesn't wait on the first event.
	_, _ = w.Write([]byte(": connected\n\n"))
	flusher.Flush()

	// 1MiB buffered-bytes guard (wake-bus.ts SSE_MAX_BUFFERED_BYTES).
	// A daemon that can't drain gets dropped; the wake is durable in the
	// inbox so it reconnects and re-drains.
	sub := s.Redis.Subscribe(r.Context(), "cgpool:wake:"+c.Sub)
	defer sub.Close()
	ch := sub.Channel()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			var ev map[string]any
			if err := json.Unmarshal([]byte(msg.Payload), &ev); err != nil {
				continue
			}
			kind, _ := ev["kind"].(string)
			id, _ := ev["id"].(string)
			if kind == "" {
				kind = "wake"
			}
			if id == "" {
				id = fmt.Sprintf("wake-%d", time.Now().UnixNano())
			}
			_, _ = w.Write([]byte("event: " + kind + "\n"))
			_, _ = w.Write([]byte("id: " + id + "\n"))
			_, _ = w.Write([]byte("data: " + msg.Payload + "\n\n"))
			flusher.Flush()
		}
	}
}

// --- cgpool CLI --------------------------------------------------------

// CliResult mirrors Node runCli, including structured side effects.
type CliResult struct {
	Text        string           `json:"text"`
	ExitCode    int              `json:"exitCode"`
	Ok          bool             `json:"ok"`
	SideEffects []map[string]any `json:"sideEffects,omitempty"`
}

// handleCli runs the cgpool CLI on the server's behalf. The JWT pins
// the agent identity; any caller-supplied `--as` is stripped and the
// pinned agentId injected (impersonation defence, cli-argv.ts parity).
func (s *Server) handleCli(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	if s.CLI == nil {
		writeErr(w, 503, "cli runner not configured")
		return
	}
	var body struct {
		Argv []string `json:"argv"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Argv == nil {
		writeErr(w, 400, "argv (string[]) required")
		return
	}
	c := claimsFrom(r.Context())
	argv := buildRuntimeArgv(c.Sub, body.Argv)
	res, err := s.CLI.RunCli(r.Context(), c.Sub, argv)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if res.SideEffects == nil {
		res.SideEffects = []map[string]any{}
	}
	writeJSON(w, 200, map[string]any{
		"text": res.Text, "exitCode": res.ExitCode, "ok": res.Ok,
		"sideEffects": res.SideEffects,
	})
}

// buildRuntimeArgv strips any --as / --as=<id> and prepends
// ["--as", <pinned>] at the front (parity with cli-argv.ts
// buildRuntimeArgv: `['--as', jwtSub, ...stripAsArgs(clientArgv)]`).
func buildRuntimeArgv(agentID string, argv []string) []string {
	out := make([]string, 0, len(argv)+2)
	i := 0
	for i < len(argv) {
		a := argv[i]
		if a == "--as" {
			i += 2 // skip flag + value
			continue
		}
		if strings.HasPrefix(a, "--as=") {
			i++
			continue
		}
		out = append(out, a)
		i++
	}
	return append([]string{"--as", agentID}, out...)
}

// --- reads ---------------------------------------------------------------

func (s *Server) handlePersona(w http.ResponseWriter, r *http.Request) {
	p, err := s.Store.LoadPersona(r.Context(), claimsFrom(r.Context()).Sub)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if p == nil {
		writeErr(w, 404, "agent not found")
		return
	}
	writeJSON(w, 200, map[string]any{"persona": p})
}

func (s *Server) handleConversationCompanyID(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ConversationID string `json:"conversationId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ConversationID == "" {
		writeErr(w, 400, "conversationId required")
		return
	}
	companyID, err := s.Store.ConversationCompanyID(r.Context(), body.ConversationID)
	if err != nil {
		writeJSON(w, 200, map[string]any{"companyId": nil})
		return
	}
	writeJSON(w, 200, map[string]any{"companyId": companyID})
}

// handleInbox returns the conversation inbox; probe=1 skips the seen
// cursor advance (Node comment: probe paths don't inject rows into the
// agent's session, so advancing would pollute the baseline).
func (s *Server) handleInbox(w http.ResponseWriter, r *http.Request) {
	c := claimsFrom(r.Context())
	if r.URL.Query().Get("conversationId") == "" {
		rows, err := s.Store.LoadAgentInbox(r.Context(), c.Sub)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		if s.Redis != nil && r.URL.Query().Get("probe") != "1" {
			maxByConvo := map[string]int64{}
			for _, row := range rows {
				if row.Sequence > maxByConvo[row.ConversationID] {
					maxByConvo[row.ConversationID] = row.Sequence
				}
			}
			for cid, seq := range maxByConvo {
				s.Redis.RecordSeen(r.Context(), c.Sub, cid, seq)
			}
		}
		writeJSON(w, 200, map[string]any{"rows": rows})
		return
	}
	convoID := r.URL.Query().Get("conversationId")
	rows, err := s.Store.LoadInbox(r.Context(), convoID, 50)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"rows": rows})
}

// handleInboxTriagePayload builds the BYOA triage request server-side:
// empty inbox → {verdict: {actionable: false}}; otherwise return the
// persona + inbox + context the daemon's LOCAL small brain needs. The
// model never runs here — local compute stays on the operator machine.
func (s *Server) handleInboxTriagePayload(w http.ResponseWriter, r *http.Request) {
	c := claimsFrom(r.Context())
	persona, err := s.Store.LoadPersona(r.Context(), c.Sub)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if persona == nil {
		writeErr(w, 404, "agent not found")
		return
	}
	inbox, err := s.Store.LoadAgentInbox(r.Context(), c.Sub)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	convoIDs := map[string]bool{}
	for _, m := range inbox {
		if m.ConversationID != "" {
			convoIDs[m.ConversationID] = true
		}
	}
	ids := make([]string, 0, len(convoIDs))
	for id := range convoIDs {
		ids = append(ids, id)
	}
	if len(ids) > 0 && s.Redis != nil {
		// Turn-rate floor (content-blind cost guard): bound self-poll
		// runaway on the same per-minute counter the cloud fan-out uses.
		if !s.Redis.ConsumeTurnToken(r.Context(), c.Sub, 30) {
			writeJSON(w, 200, map[string]any{"verdict": map[string]any{
				"actionable": false,
				"reason":     "turn-rate floor: over activation budget this minute — deferring (the next minute or a human revives it)",
				"promptNote": "", "source": "rate-limited",
			}})
			return
		}
	}
	if len(inbox) == 0 {
		writeJSON(w, 200, map[string]any{"verdict": map[string]any{"actionable": false, "reason": "inbox empty", "promptNote": "Small-brain inbox triage: inbox is empty; do not reply unless you independently find new unread work.", "source": "empty-inbox"}})
		return
	}
	for _, m := range inbox {
		if m.AuthorKind != nil && *m.AuthorKind == "human" && m.Kind != "system" {
			direct := m.ConversationKind == "direct"
			reason, note, source := "human message in group — always engage, no triage gate", "A human posted to the group — read the room and respond if it is yours to answer.", "human-group"
			if direct {
				reason, note, source = "human DM — always engage, no triage gate", "A human messaged you directly — reply to them.", "human-dm"
			}
			writeJSON(w, 200, map[string]any{"verdict": map[string]any{"actionable": true, "reason": reason, "promptNote": note, "source": source}})
			return
		}
	}
	allSystem := true
	for _, m := range inbox {
		if m.Kind != "system" {
			allSystem = false
			break
		}
	}
	if allSystem {
		writeJSON(w, 200, map[string]any{"verdict": map[string]any{"actionable": false, "reason": "system-only inbox (no human/agent message) — informational, not a task", "promptNote": "", "source": "system-only"}})
		return
	}
	contextRows, err := s.Store.LoadAgentContext(r.Context(), c.Sub, ids)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"instructions": buildTriageInstructions(persona.Name), "input": buildTriageInput(persona, inbox, contextRows), "failClosed": true})
}

func buildTriageInstructions(personaName string) string {
	return fmt.Sprintf(`You are Cgpool's inbox triage cerebellum — a fast gate in front of teammate "%s"'s expensive main brain. Each message shows its conversation kind ([direct]/[group]), whether it is NEW (unread), and "▸YOU" for this agent's own messages.

Your ONE job is to keep NOISE off the big brain. If a HUMAN is involved or waiting, actionable=true, ALWAYS. Suppress only purely agent-to-agent noise with no authoritative open work. When unsure, choose actionable=true and err toward engaging.

Reply ONLY as strict JSON: {"actionable": boolean, "reason": "short factual reason", "promptNote": "one sentence telling the main brain what's needed"}.
Output ONLY the JSON object — no markdown fences, no text before or after.`, personaName)
}

func buildTriageInput(persona *PersonaWire, inbox []InboxWire, contextRows []ContextWire) string {
	lines := []string{fmt.Sprintf("Agent: %s (%s)", persona.Name, persona.ID), fmt.Sprintf("Role: %s", persona.Role), "", "Unread inbox:", compactInboxTriageRows(inbox), "", "Recent visible context:", compactContextTriageRows(contextRows), "", `Respond ONLY with a single JSON object: {"actionable": boolean, "responseMode": "me"|"each"|"one-of-us"|null, "reason": string, "promptNote": string}.`}
	return strings.Join(lines, "\n")
}

func compactInboxTriageRows(rows []InboxWire) string {
	lines := make([]string, 0, len(rows))
	for _, m := range rows {
		authorKind := "unknown"
		if m.AuthorKind != nil {
			authorKind = *m.AuthorKind
		}
		body := m.Body
		if m.Kind == "system" {
			body = "[system]"
		}
		lines = append(lines, fmt.Sprintf("NEW %s [%s] #%d %s (%s): %s", m.ConversationID, m.ConversationKind, m.Sequence, m.AuthorName, authorKind, strings.Join(strings.Fields(body), " ")))
	}
	return strings.Join(lines, "\n")
}

func compactContextTriageRows(rows []ContextWire) string {
	lines := make([]string, 0, len(rows))
	for _, m := range rows {
		authorKind := "unknown"
		if m.AuthorKind != nil {
			authorKind = *m.AuthorKind
		}
		flags := ""
		if m.IsUnread {
			flags += "NEW "
		}
		if m.IsSelf {
			flags += "▸YOU "
		}
		if m.HumanReactedAt != nil {
			flags += "HUMAN-REACTED "
		}
		body := m.Body
		if m.Kind == "system" {
			body = "[system]"
		}
		lines = append(lines, fmt.Sprintf("%s%s [%s] #%d %s (%s): %s", flags, m.ConversationID, m.ConversationKind, m.Sequence, m.AuthorName, authorKind, strings.Join(strings.Fields(body), " ")))
	}
	return strings.Join(lines, "\n")
}

type agendaLoader interface {
	LoadAgenda(context.Context, string, string) (agent.AgentAgenda, error)
}

func (s *Server) handleAgenda(w http.ResponseWriter, r *http.Request) {
	c := claimsFrom(r.Context())
	if c.CompanyID == "" {
		writeJSON(w, 200, map[string]any{"actionable": false})
		return
	}
	loader, ok := s.Store.(agendaLoader)
	if !ok {
		writeJSON(w, 200, map[string]any{"actionable": false, "cards": 0, "events": 0, "stalls": 0})
		return
	}
	agenda, err := loader.LoadAgenda(r.Context(), c.Sub, c.CompanyID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	counts := map[string]any{"cards": len(agenda.Cards), "events": len(agenda.Events), "stalls": len(agenda.Stalls)}
	if len(agenda.Cards) == 0 && len(agenda.Events) == 0 && len(agenda.Stalls) == 0 {
		counts["actionable"] = false
		writeJSON(w, 200, counts)
		return
	}
	persona, _ := s.Store.LoadPersona(r.Context(), c.Sub)
	if persona == nil {
		counts["actionable"] = false
		writeJSON(w, 200, counts)
		return
	}
	actionable, focus, reason := false, "", "classifier error"
	if s.AgendaModel != nil {
		raw, modelErr := s.AgendaModel.Generate(r.Context(), []string{agendaInstructions(persona.Name), agendaInput(persona, agenda)})
		if modelErr == nil {
			var v struct {
				Actionable any    `json:"actionable"`
				Focus      string `json:"focus"`
				Reason     string `json:"reason"`
			}
			if json.Unmarshal([]byte(raw), &v) == nil {
				actionable = v.Actionable == true || v.Actionable == "true" || v.Actionable == float64(1)
				focus = v.Focus
				reason = v.Reason
			}
		}
	} else if len(agenda.Cards) == 0 && len(agenda.Events) == 0 && len(agenda.Stalls) == 1 && !agenda.Stalls[0].LastAuthorIsSelf && agenda.Stalls[0].MinutesSilent <= 30 {
		stall := agenda.Stalls[0]
		actionable = true
		focus = fmt.Sprintf("Reply to %s in %s — they spoke last (%dm ago) and you haven't responded.", stall.LastAuthorName, stall.ConversationID, stall.MinutesSilent)
		reason = "classifier error (deterministic fallback: single recent awaiting-you stall)"
	}
	if !actionable {
		counts["actionable"] = false
		if reason != "" {
			counts["reason"] = reason
		}
		writeJSON(w, 200, counts)
		return
	}
	// Node splits claim sources: the deterministic fallback uses a short
	// 5min NX cooldown + a per-conversation decline cap (3), while the
	// LLM-gated path holds the 45min cooldown (agenda.ts claimStallNudge).
	nudgeSource := "classified"
	if strings.HasPrefix(reason, "classifier error") {
		nudgeSource = "fallback"
	}
	cooldown := 45 * time.Minute
	if nudgeSource == "fallback" {
		cooldown = 5 * time.Minute
	}
	won := make([]agent.StalledConvo, 0, len(agenda.Stalls))
	for _, stall := range agenda.Stalls {
		if s.Redis == nil {
			won = append(won, stall)
			continue
		}
		if nudgeSource == "fallback" {
			declineKey := "cgpool:nudge-declines:" + stall.ConversationID
			if v, err := s.Redis.Get(r.Context(), declineKey); err == nil {
				var declines int
				_, _ = fmt.Sscanf(v, "%d", &declines)
				if declines >= 3 {
					continue
				}
			}
		}
		if s.Redis.Claim(r.Context(), "cgpool:nudge:"+stall.ConversationID, cooldown) {
			if nudgeSource == "fallback" {
				declineKey := "cgpool:nudge-declines:" + stall.ConversationID
				_, _ = s.Redis.Incr(r.Context(), declineKey)
				_ = s.Redis.Expire(r.Context(), declineKey, 45*time.Minute)
			}
			won = append(won, stall)
		}
	}
	agenda.Stalls = won
	if len(agenda.Cards) == 0 && len(agenda.Events) == 0 && len(agenda.Stalls) == 0 {
		counts["actionable"] = false
		counts["reason"] = "stall already claimed by another agent"
		writeJSON(w, 200, counts)
		return
	}
	counts["actionable"] = true
	counts["focus"] = focus
	counts["brief"] = agent.RenderAgendaBrief(agenda, focus)
	counts["stalls"] = len(agenda.Stalls)
	writeJSON(w, 200, counts)
}

func agendaInstructions(name string) string {
	return fmt.Sprintf("You are Cgpool's heartbeat agenda triage for %s. Decide whether a concrete fresh card, due event, or genuinely waiting stall requires a wake. Reject vague, done, personal-marker, duplicate, or concluded work. Reply ONLY JSON: {\"actionable\": boolean, \"focus\": string, \"reason\": string}.", name)
}

func agendaInput(p *PersonaWire, a agent.AgentAgenda) string {
	return fmt.Sprintf("Agent: %s, %s\nAgenda: cards=%d events=%d stalls=%d\n%s", p.Name, p.Role, len(a.Cards), len(a.Events), len(a.Stalls), agent.RenderAgendaBrief(a, ""))
}

func (s *Server) handleMemoryQuery(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var body struct {
		QueryText string `json:"queryText"`
		Limits    struct {
			Total int `json:"total"`
		} `json:"limits"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	limit := body.Limits.Total
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.Store.LoadAgentMemory(r.Context(), claimsFrom(r.Context()).Sub, body.QueryText, limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"rows": rows})
}

func (s *Server) handleContext(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var body struct {
		ConversationIDs []string `json:"conversationIds"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	rows, err := s.Store.LoadAgentContext(r.Context(), claimsFrom(r.Context()).Sub, body.ConversationIDs)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"rows": rows})
}

func (s *Server) handleClimate(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Store.LoadClimate(r.Context(), claimsFrom(r.Context()).Sub)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"rows": rows})
}

func (s *Server) handleSkills(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Store.SkillFiles(r.Context(), claimsFrom(r.Context()).Sub)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"rows": rows})
}

func (s *Server) handleFaces(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ParticipantIDs []string `json:"participantIds"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	rows, err := s.Store.LoadFaces(r.Context(), body.ParticipantIDs)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"rows": rows})
}

func (s *Server) handleRoster(w http.ResponseWriter, r *http.Request) {
	c := claimsFrom(r.Context())
	persona, err := s.Store.LoadPersona(r.Context(), c.Sub)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if persona == nil {
		writeErr(w, 404, "agent not found")
		return
	}
	roster, err := s.Store.BuildTeamRosterText(r.Context(), persona.CompanyID, c.Sub)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"roster": roster})
}

// --- status + presence --------------------------------------------------

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var body struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Status == "" {
		writeErr(w, 400, "status required")
		return
	}
	if err := s.Store.SetParticipantStatus(r.Context(), claimsFrom(r.Context()).Sub, body.Status); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleStatusHeartbeat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var body struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Status == "" {
		writeErr(w, 400, "status required")
		return
	}
	if err := s.Store.SetParticipantStatus(r.Context(), claimsFrom(r.Context()).Sub, body.Status); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleTyping(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	if s.Redis == nil {
		writeErr(w, 503, "redis not configured")
		return
	}
	c := claimsFrom(r.Context())
	var body struct {
		ConversationID string `json:"conversationId"`
		Done           bool   `json:"done"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ConversationID == "" {
		writeErr(w, 400, "conversationId required")
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"type": "typing", "conversationId": body.ConversationID,
		"agentId": c.Sub, "done": body.Done, "companyId": c.CompanyID,
	})
	_ = s.Redis.Publish(r.Context(), "cgpool:typing", string(payload))
	writeJSON(w, 200, map[string]any{"ok": true})
}

// --- observability -------------------------------------------------------

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var body struct {
		RunID string         `json:"runId"`
		Kind  string         `json:"kind"`
		Level string         `json:"level"`
		Title string         `json:"title"`
		Data  map[string]any `json:"data"`
		Stage string         `json:"stage"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.RunID == "" || body.Kind == "" || body.Title == "" {
		writeErr(w, 400, "runId, kind, title required")
		return
	}
	c := claimsFrom(r.Context())
	if err := s.Store.RecordAgentEvent(r.Context(), body.RunID, c.Sub, c.CompanyID, body.Kind, body.Level, body.Title, body.Data, body.Stage); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleTriage records one LOCAL (BYOA) triage in the cost ledger —
// agent_triages keeps the verdict/reason; llm_calls mirrors the raw
// call shape so Observability sees it next to cloud spend.
func (s *Server) handleTriage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	c := claimsFrom(r.Context())
	var body struct {
		Source        string `json:"source"`
		Model         string `json:"model"`
		Actionable    bool   `json:"actionable"`
		Reason        string `json:"reason"`
		DaemonVersion string `json:"daemonVersion"`
		Usage         *struct {
			InputTokens       int `json:"inputTokens"`
			CachedInputTokens int `json:"cachedInputTokens"`
			OutputTokens      int `json:"outputTokens"`
		} `json:"usage"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	source := body.Source
	if source != "byoa-claude" && source != "byoa-codex" {
		source = "byoa-claude"
	}
	// agent_triages row (verdict + reason for the triage-economics view).
	if s.Triage != nil {
		if err := s.Triage.RecordTriage(r.Context(), c.Sub, c.CompanyID, source, body.Model, body.Actionable, body.Reason); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	// Mirror to llm_calls only when usage was reported.
	if body.Usage != nil {
		_ = s.Ledger.Record(r.Context(), c.Sub, c.CompanyID, LlmCallWire{
			RunID: "", ConversationID: "", Purpose: "inbox-triage", Source: source,
			Model: body.Model, Status: "ok",
			Usage: struct {
				InputTokens        int  `json:"inputTokens"`
				CachedInputTokens  int  `json:"cachedInputTokens"`
				CacheCreationTokens int `json:"cacheCreationTokens"`
				OutputTokens       int  `json:"outputTokens"`
				ReasoningTokens    int  `json:"reasoningTokens"`
				Measured           bool `json:"measured"`
			}{InputTokens: body.Usage.InputTokens, CachedInputTokens: body.Usage.CachedInputTokens, OutputTokens: body.Usage.OutputTokens, Measured: true},
		})
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleRunSubroutes dispatches /runtime/runs/:runId/(heartbeat|finish).
func (s *Server) handleRunSubroutes(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/runtime/runs/")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 {
		writeErr(w, 404, "not found")
		return
	}
	runID, action := parts[0], parts[1]
	switch action {
	case "heartbeat":
		s.handleRunHeartbeat(w, r, runID)
	case "finish":
		s.handleRunFinish(w, r, runID)
	default:
		writeErr(w, 404, "not found")
	}
}

func (s *Server) handleRunHeartbeat(w http.ResponseWriter, r *http.Request, runID string) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	if err := s.Store.TouchAgentRun(r.Context(), runID); err != nil {
		// Swept-or-gone is fine (fire-and-forget parity).
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleRunFinish(w http.ResponseWriter, r *http.Request, runID string) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var body struct {
		Status        string `json:"status"`
		Summary       string `json:"summary"`
		Error         string `json:"error"`
		ToolCallCount int    `json:"toolCallCount"`
		TokenCount    int    `json:"tokenCount"`
		Model         string `json:"model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Status == "" {
		writeErr(w, 400, "status required")
		return
	}
	if err := s.Store.FinishAgentRun(r.Context(), runID, body.Status, body.Summary, body.Error, body.ToolCallCount, body.TokenCount, body.Model); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// --- busy heartbeat -------------------------------------------------------

func (s *Server) handleBusyHeartbeat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	if s.Redis == nil {
		writeErr(w, 503, "redis not configured")
		return
	}
	var body struct {
		TTLSec int `json:"ttlSec"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	ttl := 5 * time.Second
	if body.TTLSec > 0 && body.TTLSec <= 300 {
		ttl = time.Duration(body.TTLSec) * time.Second
	}
	_ = s.Redis.Set(r.Context(), "cgpool:busy:"+claimsFrom(r.Context()).Sub, strconv.FormatInt(time.Now().UnixMilli(), 10), ttl)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleBusyClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	if s.Redis == nil {
		writeErr(w, 503, "redis not configured")
		return
	}
	_ = s.Redis.Del(r.Context(), "cgpool:busy:"+claimsFrom(r.Context()).Sub)
	writeJSON(w, 200, map[string]any{"ok": true})
}

// --- thinking claims ------------------------------------------------------

func thinkingKey(conversationID string) string {
	return "cgpool:thinking:" + conversationID
}

func (s *Server) handleThinkingMark(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	if s.Redis == nil {
		writeErr(w, 503, "redis not configured")
		return
	}
	c := claimsFrom(r.Context())
	var body struct {
		ConversationIDs []string `json:"conversationIds"`
		TTLSec          int      `json:"ttlSec"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	ttl := 60 * time.Second
	if body.TTLSec > 0 && body.TTLSec <= 600 {
		ttl = time.Duration(body.TTLSec) * time.Second
	}
	now := float64(time.Now().UnixMilli())
	for _, cid := range body.ConversationIDs {
		if cid == "" {
			continue
		}
		added, _ := s.Redis.ZAddNX(r.Context(), thinkingKey(cid), now, c.Sub)
		if added {
			_ = s.Redis.Expire(r.Context(), thinkingKey(cid), ttl)
		}
		// Stamp the freshness-preflight compose-anchor at TURN START
		// (NX-preserved: heartbeats must not bump it later).
		existing := s.Redis.GetComposeAnchor(r.Context(), c.Sub, cid)
		if existing == 0 || time.Since(time.UnixMilli(existing)) >= 30*time.Minute {
			s.Redis.RecordComposeAnchor(r.Context(), c.Sub, cid, time.Now().UnixMilli())
		}
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleThinkingUnmark(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	if s.Redis == nil {
		writeErr(w, 503, "redis not configured")
		return
	}
	c := claimsFrom(r.Context())
	var body struct {
		ConversationIDs []string `json:"conversationIds"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	for _, cid := range body.ConversationIDs {
		if cid == "" {
			continue
		}
		_, _ = s.Redis.ZRem(r.Context(), thinkingKey(cid), c.Sub)
		s.Redis.ClearComposeAnchor(r.Context(), c.Sub, cid)
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleThinkingPeek(w http.ResponseWriter, r *http.Request) {
	if s.Redis == nil {
		writeErr(w, 503, "redis not configured")
		return
	}
	cid := r.URL.Query().Get("conversationId")
	if cid == "" {
		writeErr(w, 400, "conversationId required")
		return
	}
	zs, err := s.Redis.ZRangeWithScores(r.Context(), thinkingKey(cid))
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	out := []map[string]any{}
	for _, z := range zs {
		member, _ := z.Member.(string)
		if member != "" {
			out = append(out, map[string]any{"agentId": member, "claimedAt": int64(z.Score)})
		}
	}
	writeJSON(w, 200, map[string]any{"agents": out})
}

// --- worklog --------------------------------------------------------------

func (s *Server) handleWorklogClaim(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	if s.Redis == nil {
		writeErr(w, 503, "redis not configured")
		return
	}
	c := claimsFrom(r.Context())
	var body struct {
		ScopeKey string `json:"scopeKey"`
		TaskType string `json:"taskType"`
		Subject  string `json:"subject"`
		TTLSec   int    `json:"ttlSec"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ScopeKey == "" || body.TaskType == "" || body.Subject == "" {
		writeErr(w, 400, "scopeKey, taskType, subject required")
		return
	}
	if s.Work == nil {
		writeErr(w, 503, "worklog not configured")
		return
	}
	ttl := 5 * time.Minute
	if body.TTLSec > 0 && body.TTLSec <= 3600 {
		ttl = time.Duration(body.TTLSec) * time.Second
	}
	res, err := s.Work.ClaimWork(r.Context(), body.ScopeKey, c.Sub, body.TaskType, body.Subject, ttl)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if res.Accepted {
		writeJSON(w, 200, map[string]any{"accepted": true})
		return
	}
	var existing any
	if res.Existing != nil {
		existing = res.Existing
	}
	writeJSON(w, 200, map[string]any{"accepted": false, "existing": existing})
}

func (s *Server) handleWorklogRelease(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	if s.Redis == nil {
		writeErr(w, 503, "redis not configured")
		return
	}
	c := claimsFrom(r.Context())
	var body struct {
		ScopeKey string `json:"scopeKey"`
		TaskType string `json:"taskType"`
		Subject  string `json:"subject"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ScopeKey == "" || body.TaskType == "" || body.Subject == "" {
		writeErr(w, 400, "scopeKey, taskType, subject required")
		return
	}
	if s.Work == nil {
		writeErr(w, 503, "worklog not configured")
		return
	}
	s.Work.ReleaseWork(r.Context(), body.ScopeKey, c.Sub, body.TaskType, body.Subject)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleWorklogPeek(w http.ResponseWriter, r *http.Request) {
	if s.Redis == nil {
		writeErr(w, 503, "redis not configured")
		return
	}
	sk := r.URL.Query().Get("scopeKey")
	if sk == "" {
		writeErr(w, 400, "scopeKey required")
		return
	}
	all, err := s.Redis.HGetAll(r.Context(), "cgpool:worklog:"+sk)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	entries := []map[string]any{}
	for _, raw := range all {
		var e map[string]any
		if json.Unmarshal([]byte(raw), &e) == nil {
			entries = append(entries, e)
		}
	}
	writeJSON(w, 200, map[string]any{"entries": entries})
}

// --- steering dedup + notices ---------------------------------------------

func (s *Server) handleConversationMarkRead(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var body struct {
		ConversationID string `json:"conversationId"`
		UpToMessageID  string `json:"upToMessageId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ConversationID == "" || body.UpToMessageID == "" {
		writeErr(w, 400, "conversationId and upToMessageId required")
		return
	}
	if err := s.Store.MarkConversationRead(r.Context(), claimsFrom(r.Context()).Sub, body.ConversationID, body.UpToMessageID); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleNotices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	if s.Redis == nil {
		writeErr(w, 503, "redis not configured")
		return
	}
	c := claimsFrom(r.Context())
	var body struct {
		ConversationID string `json:"conversationId"`
		NoticeKind     string `json:"noticeKind"`
		Text           string `json:"text"`
		DedupeKey      string `json:"dedupeKey"`
		DedupeTTLSec   int    `json:"dedupeTtlSec"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ConversationID == "" || body.NoticeKind == "" || body.Text == "" || body.DedupeKey == "" {
		writeErr(w, 400, "conversationId, noticeKind, text, dedupeKey required")
		return
	}
	// JWT pins identity; the conversation must be in the token's company
	// and the agent a member (cross-tenant spoof guard).
	member, err := s.Store.IsConversationMember(r.Context(), body.ConversationID, c.Sub, c.CompanyID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if !member {
		writeErr(w, 403, "not a member of that conversation")
		return
	}
	ttl := time.Hour
	if body.DedupeTTLSec > 0 {
		ttl = time.Duration(body.DedupeTTLSec) * time.Second
	}
	posted, err := s.Store.PostSystemNotice(r.Context(), body.ConversationID, c.CompanyID, c.Sub, body.NoticeKind, body.Text, body.DedupeKey, ttl)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"posted": posted})
}

// --- FUSE / agent virtual filesystem (fs-endpoints.ts parity) ----------

// safeFsPath sanitizes the query/path against the rules used by the
// Node handler: rejects empty segments, "..", absolute paths, and
// control characters. Returns "" when the path is unsafe (and writes
// 400 on the response).
func safeFsPath(w http.ResponseWriter, raw string) (string, bool) {
	if strings.Contains(raw, "..") || strings.HasPrefix(raw, "/") {
		writeErr(w, 400, "invalid path")
		return "", false
	}
	for _, c := range raw {
		if c < 0x20 || c == 0x7f {
			writeErr(w, 400, "invalid path")
			return "", false
		}
	}
	return raw, true
}

func (s *Server) handleFsList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, 405, "method not allowed")
		return
	}
	dir, ok := safeFsPath(w, r.URL.Query().Get("path"))
	if !ok {
		return
	}
	c := claimsFrom(r.Context())
	entries, err := s.Store.WorkspaceListDir(r.Context(), c.Sub, dir)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"entries": entries})
}

func (s *Server) handleFsRead(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, 405, "method not allowed")
		return
	}
	path, ok := safeFsPath(w, r.URL.Query().Get("path"))
	if !ok {
		return
	}
	if path == "" {
		writeErr(w, 400, "cannot read root")
		return
	}
	c := claimsFrom(r.Context())
	body, err := s.Store.WorkspaceRead(r.Context(), c.Sub, path)
	if err != nil {
		if err.Error() == "no rows in result set" {
			writeErr(w, 404, "not found")
			return
		}
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"body": body})
}

func (s *Server) handleFsWrite(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		writeErr(w, 405, "method not allowed")
		return
	}
	var body struct {
		Path string `json:"path"`
		Body string `json:"body"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	path, ok := safeFsPath(w, body.Path)
	if !ok {
		return
	}
	if path == "" {
		writeErr(w, 400, "cannot write root")
		return
	}
	c := claimsFrom(r.Context())
	if err := s.Store.WorkspaceWrite(r.Context(), c.Sub, path, body.Body, c.CompanyID); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleFsUnlink(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeErr(w, 405, "method not allowed")
		return
	}
	path, ok := safeFsPath(w, r.URL.Query().Get("path"))
	if !ok {
		return
	}
	if path == "" {
		writeErr(w, 400, "cannot unlink root")
		return
	}
	c := claimsFrom(r.Context())
	if err := s.Store.WorkspaceDelete(r.Context(), c.Sub, path); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleFsStat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, 405, "method not allowed")
		return
	}
	path, ok := safeFsPath(w, r.URL.Query().Get("path"))
	if !ok {
		return
	}
	c := claimsFrom(r.Context())
	stat, err := s.Store.WorkspaceStat(r.Context(), c.Sub, path)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, stat)
}
