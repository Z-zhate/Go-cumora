package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

func (s *Server) handleDirectConversation(w http.ResponseWriter, r *http.Request) {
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
	var body struct {
		OtherID string `json:"otherId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, 400, "invalid body")
		return
	}
	id, created, err := s.Convos.Direct(r.Context(), companyID, userID, body.OtherID)
	if err != nil {
		msg := err.Error()
		if msg == "unknown participant" {
			writeErr(w, 404, msg)
		} else {
			writeErr(w, 400, msg)
		}
		return
	}
	if created {
		writeJSON(w, 201, map[string]any{"id": id, "created": true})
	} else {
		writeJSON(w, 200, map[string]any{"id": id, "created": false})
	}
}

func (s *Server) handleConversationAux(w http.ResponseWriter, r *http.Request, convoID, action string) {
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
	if s.Convos == nil {
		writeErr(w, 500, "conversations not configured")
		return
	}
	switch action {
	case "title":
		var b struct {
			Title string `json:"title"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		title, err := s.Convos.Rename(r.Context(), s.Redis, companyID, userID, convoID, b.Title)
		if err != nil {
			if err.Error() == "not found" {
				writeErr(w, 404, err.Error())
			} else if strings.Contains(err.Error(), "only members") {
				writeErr(w, 403, err.Error())
			} else {
				writeErr(w, 400, err.Error())
			}
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "title": title})
	case "project":
		var b struct {
			ProjectID *string `json:"projectId"`
		}
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			writeErr(w, 400, "projectId required (string or null to detach)")
			return
		}
		pid, err := s.Convos.SetProject(r.Context(), s.Redis, companyID, userID, convoID, b.ProjectID)
		if err != nil {
			if err.Error() == "not found" {
				writeErr(w, 404, err.Error())
			} else if strings.Contains(err.Error(), "only members") {
				writeErr(w, 403, err.Error())
			} else {
				writeErr(w, 400, err.Error())
			}
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "projectId": pid})
	case "pin":
		var b struct {
			Pinned *bool `json:"pinned"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		next, err := s.Convos.Pin(r.Context(), companyID, userID, convoID, b.Pinned)
		if err != nil {
			writeErr(w, 404, "not found")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "pinned": next})
	case "mute":
		var b struct {
			Mute  *bool   `json:"mute"`
			Until *string `json:"until"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		mute := true
		if b.Mute != nil {
			mute = *b.Mute
		}
		var until *time.Time
		if b.Until != nil {
			d, err := time.Parse(time.RFC3339, *b.Until)
			if err != nil {
				writeErr(w, 400, "invalid until timestamp")
				return
			}
			until = &d
		}
		out, err := s.Convos.Mute(r.Context(), companyID, userID, convoID, mute, until)
		if err != nil {
			if err.Error() == "not found" {
				writeErr(w, 404, err.Error())
			} else if err.Error() == "not a member" {
				writeErr(w, 403, err.Error())
			} else {
				writeErr(w, 400, err.Error())
			}
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "muted": mute, "mutedUntil": out})
	case "members":
		var b struct {
			ID string `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		newMember := strings.TrimSpace(b.ID)
		if newMember == "" {
			writeErr(w, 400, "id required")
			return
		}
		members, already, err := s.Convos.AddMember(r.Context(), companyID, userID, convoID, newMember)
		if err != nil {
			if err.Error() == "not found" {
				writeErr(w, 404, err.Error())
			} else if strings.Contains(err.Error(), "only members") {
				writeErr(w, 403, err.Error())
			} else {
				writeErr(w, 400, err.Error())
			}
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "members": members, "alreadyIn": already})
	case "leave":
		members, err := s.Convos.Leave(r.Context(), companyID, userID, convoID)
		if err != nil {
			if err.Error() == "not found" {
				writeErr(w, 404, err.Error())
			} else if strings.Contains(err.Error(), "direct") {
				writeErr(w, 400, err.Error())
			} else {
				writeErr(w, 409, err.Error())
			}
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "members": members})
	case "typing":
		var b struct {
			Done bool `json:"done"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		var members []string
		if err := s.Agent.Pool.QueryRow(r.Context(), `SELECT members FROM conversations WHERE id=$1 AND company_id=$2`, convoID, companyID).Scan(&members); err != nil {
			writeErr(w, 404, "not found")
			return
		}
		if !contains(members, userID) {
			writeErr(w, 404, "not found")
			return
		}
		if s.Redis != nil {
			p, _ := json.Marshal(map[string]any{"type": "typing", "conversationId": convoID, "agentId": userID, "done": b.Done, "companyId": companyID})
			_ = s.Redis.Publish(r.Context(), "cumora:typing", string(p))
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	default:
		writeErr(w, 404, "not found")
	}
}
