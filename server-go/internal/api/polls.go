// Polls REST surface (router.ts /polls parity). The endpoints are thin:
// validation + membership live in the shared core (agent store Poll*,
// the same functions the `cumora poll` CLI uses — Node keeps HTTP and
// CLI in lockstep the same way via polls.ts).
//
//	POST /polls                  → 201 {messageId, sequence, poll}
//	POST /polls/:messageId/vote  → 200 {tallies, poll}
//	POST /polls/:messageId/close → 200 {closed, poll}
package api

import (
	"encoding/json"
	"net/http"
	"strings"
)

// handlePolls routes the /polls subtree.
func (s *Server) handlePolls(w http.ResponseWriter, r *http.Request) {
	userID := r.Context().Value(userKey).(string)
	companyID := r.Header.Get("x-company-id")
	if companyID == "" {
		writeErr(w, 400, "x-company-id required")
		return
	}
	if _, err := s.Auth.ResolveCompany(r.Context(), userID, companyID); err != nil {
		writeErr(w, 403, err.Error())
		return
	}
	if s.Agent == nil || s.Redis == nil {
		writeErr(w, 500, "polls not configured")
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/polls")
	rest = strings.TrimPrefix(rest, "/")
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}

	// pollErr maps core errors to the pollHttpError parity shape.
	pollErr := func(err error) {
		if err == nil {
			return
		}
		msg := err.Error()
		switch {
		case strings.Contains(msg, "not found"),
			strings.Contains(msg, "not a member of this conversation"),
			strings.Contains(msg, "conversation not found"):
			// Uniform opaque 404 for cross-tenant / missing / non-member.
			writeErr(w, 404, "not found")
		default:
			writeErr(w, 400, msg)
		}
	}

	switch {
	case rest == "":
		var body struct {
			ConversationID   string   `json:"conversationId"`
			Question         string   `json:"question"`
			Mode             string   `json:"mode"`
			Options          []string `json:"options"`
			ExpiresInMinutes *int     `json:"expiresInMinutes"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, 400, "invalid body")
			return
		}
		if body.ConversationID == "" {
			writeErr(w, 400, "conversationId required")
			return
		}
		// Uniform 404 for cross-tenant / missing conversations before the
		// core re-checks membership (requireConversationMember parity).
		var members []string
		if err := s.Agent.Pool.QueryRow(r.Context(),
			`SELECT members FROM conversations WHERE id = $1 AND company_id = $2`,
			body.ConversationID, companyID).Scan(&members); err != nil {
			writeErr(w, 404, "not found")
			return
		}
		inMembers := false
		for _, m := range members {
			if m == userID {
				inMembers = true
				break
			}
		}
		if !inMembers {
			writeErr(w, 404, "not found")
			return
		}
		mode := "single"
		if body.Mode == "multi" {
			mode = "multi"
		}
		msgID, seq, poll, err := s.Agent.PollCreate(r.Context(), s.Redis,
			body.ConversationID, companyID, userID, body.Question, mode,
			body.Options, body.ExpiresInMinutes)
		if err != nil {
			pollErr(err)
			return
		}
		writeJSON(w, 201, map[string]any{
			"messageId": msgID, "sequence": seq, "poll": poll,
		})

	case strings.HasSuffix(rest, "/vote"):
		messageID := strings.TrimSuffix(rest, "/vote")
		var body struct {
			OptionIDs []string `json:"optionIds"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, 400, "invalid body")
			return
		}
		var optionIDs []string
		for _, o := range body.OptionIDs {
			if o != "" {
				optionIDs = append(optionIDs, o)
			}
		}
		if err := s.Agent.PollVote(r.Context(), s.Redis, companyID, messageID,
			userID, "human", optionIDs); err != nil {
			pollErr(err)
			return
		}
		_, poll, tallies, _, err := s.Agent.PollShow(r.Context(), companyID, messageID, userID)
		if err != nil {
			pollErr(err)
			return
		}
		writeJSON(w, 200, map[string]any{"tallies": tallies, "poll": poll})

	case strings.HasSuffix(rest, "/close"):
		messageID := strings.TrimSuffix(rest, "/close")
		if err := s.Agent.PollClose(r.Context(), s.Redis, companyID, messageID, userID); err != nil {
			pollErr(err)
			return
		}
		_, poll, _, _, err := s.Agent.PollShow(r.Context(), companyID, messageID, userID)
		if err != nil {
			pollErr(err)
			return
		}
		writeJSON(w, 200, map[string]any{"closed": true, "poll": poll})

	default:
		writeErr(w, 404, "not found")
	}
}
