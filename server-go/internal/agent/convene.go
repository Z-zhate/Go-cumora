// Convene orchestration (agents/convene.ts parity): after a session row
// is created by the REST layer, OrchestrateConvene drives the agent
// speech loop — each agent member produces one grounded contribution
// (convene-speech, big model sanctioned), then a convene-decision
// classifier (support model, strict JSON) summarizes whether the team
// reached a decision. Every transcript append publishes CH_CONVENE so
// live WS clients stream the session.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// ConveneModel is the LLM surface the speech loop needs. Speech passes
// persona system + moderator user turn; decision passes the strict-JSON
// classifier instructions + transcript input.
type ConveneModel interface {
	Generate(ctx context.Context, system, user string) (string, error)
}

// TurnConveneAdapter adapts the normal turn model to the two-string
// convene surface. It preserves the same ResponsesModel/provider and
// lets cmd/server wire real convene speech without a second client.
type TurnConveneAdapter struct{ Model TurnModel }

func (a TurnConveneAdapter) Generate(ctx context.Context, system, user string) (string, error) {
	if a.Model == nil {
		return "", fmt.Errorf("convene model unavailable")
	}
	return a.Model.Generate(ctx, []string{system, user})
}

// ConveneSession identifies the orchestrate target (post-INSERT shape).
type ConveneSession struct {
	ID             string
	ConversationID string
	CompanyID      string
}

// ConveneDeps bundles the collaborators OrchestrateConvene needs.
type ConveneDeps struct {
	Store  *Store
	Ledger *Ledger
	Redis  RedisAccess
	Model  ConveneModel
	// Now overrides the clock in tests.
	Now func() time.Time
}

// convenePersonaRow is the persona slice the loop resolves (personas.ts
// getPersona/getAllAgentPersonas subset: name + style + model).
type convenePersonaRow struct {
	ID    string
	Name  string
	Style string
	Model string // may be empty → purpose default
}

func (d *ConveneDeps) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

// loadConvenePersonas returns every active agent persona in the tenant
// (personas.ts getAllAgentPersonas parity).
func (d *ConveneDeps) loadConvenePersonas(ctx context.Context, companyID string) (map[string]convenePersonaRow, error) {
	rows, err := d.Store.Pool.Query(ctx, `
		SELECT id, name, COALESCE(system_prompt,''), COALESCE(model,'')
		  FROM participants
		 WHERE company_id = $1 AND kind = 'agent' AND departed_at IS NULL`,
		companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]convenePersonaRow{}
	for rows.Next() {
		var p convenePersonaRow
		if err := rows.Scan(&p.ID, &p.Name, &p.Style, &p.Model); err != nil {
			return nil, err
		}
		out[p.ID] = p
	}
	return out, rows.Err()
}

// nextTranscriptSequence is COUNT(*)+1 (convene.ts:23 parity).
func (d *ConveneDeps) nextTranscriptSequence(ctx context.Context, sessionID string) (int, error) {
	var c int
	if err := d.Store.Pool.QueryRow(ctx,
		`SELECT COUNT(*)::int FROM convene_transcript WHERE session_id = $1`,
		sessionID).Scan(&c); err != nil {
		return 0, err
	}
	return c + 1, nil
}

// appendTranscript inserts one transcript row and publishes the
// CH_CONVENE transcript event (convene.ts:31 parity).
func (d *ConveneDeps) appendTranscript(ctx context.Context, session *ConveneSession, authorID, kind, body string, decision json.RawMessage) (string, error) {
	id := newID("ct")
	seq, err := d.nextTranscriptSequence(ctx, session.ID)
	if err != nil {
		return "", err
	}
	if _, err := d.Store.Pool.Exec(ctx, `
		INSERT INTO convene_transcript (id, session_id, author_id, kind, body, sequence, decision)
		VALUES ($1,$2,$3,$4,$5,$6,$7::jsonb)`,
		id, session.ID, authorID, kind, body, seq, nullable(string(decision))); err != nil {
		return "", err
	}
	if d.Redis != nil {
		payload, _ := json.Marshal(map[string]any{
			"type": "convene", "sessionId": session.ID, "conversationId": "",
			"companyId": session.CompanyID, "kind": "transcript",
			"data": map[string]any{
				"id": id, "sessionId": session.ID, "authorId": authorID,
				"kind": kind, "body": body, "sequence": seq,
				"decision": jsonOrNull(decision), "createdAt": d.now().UTC().Format(time.RFC3339),
			},
		})
		_ = d.Redis.Publish(ctx, "cumora:convene", string(payload))
	}
	return id, nil
}

func jsonOrNull(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	return raw
}

var (
	toolCallRe      = regexp.MustCompile(`(?is)<tool_call>.*?</tool_call>`)
	functionCallRe  = regexp.MustCompile(`(?is)<function_call>.*?</function_call>`)
	toolTagBlockRe  = regexp.MustCompile(`(?is)<\|?tool[_-]?(?:call|name|args)[^>]*\|?>.*?</\|?tool[_-]?(?:call|name|args)[^>]*\|?>`)
	tripleNewlineRe = regexp.MustCompile(`\n{3,}`)
)

// sanitizeToolCallMarkup strips hallucinated tool-call XML when the LLM
// has no real tools (convene.ts:233 parity, verbatim regex set).
func sanitizeToolCallMarkup(s string) string {
	s = toolCallRe.ReplaceAllString(s, "")
	s = functionCallRe.ReplaceAllString(s, "")
	s = toolTagBlockRe.ReplaceAllString(s, "")
	return tripleNewlineRe.ReplaceAllString(s, "\n\n")
}

// OrchestrateConvene runs the speech loop + decision classifier and ends
// the session (convene.ts orchestrate parity). Failures log and still
// end the session — a stuck live row blocks the next convene.
func (d *ConveneDeps) OrchestrateConvene(ctx context.Context, session *ConveneSession, members []string, topic string) error {
	personas, err := d.loadConvenePersonas(ctx, session.CompanyID)
	if err != nil {
		d.endConvene(ctx, session)
		return fmt.Errorf("convene personas: %w", err)
	}
	nameByID := map[string]string{}
	agentMembers := make([]string, 0, len(members))
	for _, m := range members {
		if p, ok := personas[m]; ok {
			nameByID[m] = p.Name
			agentMembers = append(agentMembers, m)
		}
	}

	// Grounding: last 12 text/thought messages, oldest-first.
	grounding := []string{}
	rows, err := d.Store.Pool.Query(ctx, `
		SELECT author_id, body FROM messages
		 WHERE conversation_id = $1 AND kind IN ('text','thought')
		 ORDER BY sequence DESC LIMIT 12`, session.ConversationID)
	if err == nil {
		defer rows.Close()
		var rev []string
		for rows.Next() {
			var authorID, body string
			if err := rows.Scan(&authorID, &body); err == nil {
				name := nameByID[authorID]
				if name == "" {
					name = authorID
				}
				rev = append(rev, fmt.Sprintf("[%s]: %s", name, body))
			}
		}
		for i := len(rev) - 1; i >= 0; i-- {
			grounding = append(grounding, rev[i])
		}
	}

	for _, agentID := range agentMembers {
		d.runConveneTurn(ctx, session, agentID, personas[agentID], grounding, topic)
	}

	if summary := d.classifyDecision(ctx, session, topic); summary != nil {
		dec, _ := json.Marshal(map[string]string{"headline": summary.Headline, "body": summary.Body})
		if _, err := d.appendTranscript(ctx, session, "system", "decision", summary.Body, dec); err != nil {
			fmt.Printf("[convene] decision transcript insert failed: %v\n", err)
		}
	}
	d.endConvene(ctx, session)
	return nil
}

// runConveneTurn produces one agent's speech and appends it to the
// transcript (convene.ts:170 runAgentTurn parity).
func (d *ConveneDeps) runConveneTurn(ctx context.Context, session *ConveneSession, agentID string, persona convenePersonaRow, grounding []string, topic string) {
	_ = d.Store.SetParticipantStatus(ctx, d.Redis, agentID, "thinking")
	defer func() { _ = d.Store.SetParticipantStatus(ctx, d.Redis, agentID, "avail") }()

	// Transcript history: own rows speak as assistant, everything else
	// as user (convene.ts:192 parity).
	var hist []string
	rows, err := d.Store.Pool.Query(ctx, `
		SELECT author_id, body FROM convene_transcript
		 WHERE session_id = $1 ORDER BY sequence ASC`, session.ID)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var authorID, body string
			if err := rows.Scan(&authorID, &body); err == nil {
				role := "user"
				if authorID == agentID {
					role = "assistant"
				}
				hist = append(hist, fmt.Sprintf("%s: [%s]: %s", role, personaNameFallback(authorID), body))
			}
		}
	}
	_ = rows // name lookup beyond persona map falls back to raw id (Node getPersona cache parity)

	base := persona.Style
	if base == "" {
		base = fmt.Sprintf("You are %s.", persona.Name)
	}
	input := append(append([]string{}, grounding...), hist...)
	input = append(input, fmt.Sprintf("[Convene moderator]: %s, your turn.", persona.Name))
	system := fmt.Sprintf("%s\n\n%s\n\nYou're in a LIVE CONVENE — a real-time work session. Other team members will speak too. Be brief (1-3 sentences). Bring your own angle on the topic; don't repeat what's been said.\n\nTopic of this convene: %s", base, GlobalPrompt(), topic)
	model := EnforceModelPolicy(persona.Model, PurposeConveneSpeech)
	start := d.now()
	body := ""
	if d.Model != nil {
		out, err := d.Model.Generate(ctx, system, strings.Join(input, "\n"))
		if err != nil {
			d.recordConveneCall(ctx, session, agentID, model, start, "", err)
			fmt.Printf("[convene] speech model error for %s: %v\n", agentID, err)
			return
		}
		body = strings.TrimSpace(sanitizeToolCallMarkup(out))
	}
	if body != "" {
		d.recordConveneCall(ctx, session, agentID, model, start, body, nil)
		if _, err := d.appendTranscript(ctx, session, agentID, "text", body, nil); err != nil {
			fmt.Printf("[convene] transcript insert failed for %s: %v\n", agentID, err)
		}
	}
}

func personaNameFallback(id string) string { return id }

// conveneDecision is the classifier verdict shape (strict JSON).
type conveneDecision struct {
	Reached  bool   `json:"reached"`
	Headline string `json:"headline"`
	Body     string `json:"body"`
}

// classifyDecision asks the support model whether the team reached a
// decision (convene.ts:241 parity). Any failure → nil (no decision row).
func (d *ConveneDeps) classifyDecision(ctx context.Context, session *ConveneSession, topic string) *conveneDecision {
	var lines []string
	rows, err := d.Store.Pool.Query(ctx, `
		SELECT author_id, body FROM convene_transcript
		 WHERE session_id = $1 AND kind IN ('text','thought')
		 ORDER BY sequence ASC`, session.ID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	for rows.Next() {
		var authorID, body string
		if err := rows.Scan(&authorID, &body); err == nil {
			lines = append(lines, fmt.Sprintf("%s: %s", personaNameFallback(authorID), body))
		}
	}
	if len(lines) == 0 || d.Model == nil {
		return nil
	}
	model := EnforceModelPolicy("", PurposeConveneDecision)
	start := d.now()
	out, err := d.Model.Generate(ctx,
		`Reply ONLY with strict JSON: {"reached": boolean, "headline": "string", "body": "string"}. headline ≤ 12 words. body ≤ 40 words.`,
		fmt.Sprintf("Convene topic: %s\n\nTranscript:\n%s\n\nDid the team reach a decision? If yes summarize it. Reply as strict JSON.",
			topic, strings.Join(lines, "\n")))
	if err != nil {
		d.recordConveneCall(ctx, session, "", model, start, "", err)
		return nil
	}
	d.recordConveneCall(ctx, session, "", model, start, out, nil)
	var v conveneDecision
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		return nil
	}
	if v.Reached && v.Headline != "" && v.Body != "" {
		return &v
	}
	return nil
}

// recordConveneCall writes the llm_calls ledger row (getTrackedLlmClient
// parity: one row per convene model invocation).
func (d *ConveneDeps) recordConveneCall(ctx context.Context, session *ConveneSession, agentID, model string, start time.Time, output string, callErr error) {
	if d.Ledger == nil {
		return
	}
	c := LlmCall{
		CompanyID: session.CompanyID, AgentID: agentID, RunID: "",
		ConvoID: session.ConversationID, Model: model,
		LatencyMs: int(d.now().Sub(start).Milliseconds()),
		Extras:    map[string]any{"sessionId": session.ID},
	}
	if callErr != nil {
		c.Status = "error"
		c.Error = callErr.Error()
	} else {
		c.Status = "ok"
		c.OutTokens = len(output) / 4 // char/4 estimate — Node reads usage; local model has none
	}
	if agentID != "" {
		c.Purpose = string(PurposeConveneSpeech)
	} else {
		c.Purpose = string(PurposeConveneDecision)
	}
	_ = d.Ledger.Record(ctx, c)
}

// endConvene stamps state='ended' and publishes the ended event.
func (d *ConveneDeps) endConvene(ctx context.Context, session *ConveneSession) {
	if _, err := d.Store.Pool.Exec(ctx,
		`UPDATE convene_sessions SET state = 'ended', ended_at = NOW() WHERE id = $1`,
		session.ID); err != nil {
		fmt.Printf("[convene] end update failed: %v\n", err)
	}
	if d.Redis != nil {
		payload, _ := json.Marshal(map[string]any{
			"type": "convene", "sessionId": session.ID,
			"conversationId": session.ConversationID,
			"companyId":      session.CompanyID, "kind": "ended",
		})
		_ = d.Redis.Publish(ctx, "cumora:convene", string(payload))
	}
}
