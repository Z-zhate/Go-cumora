// Push device registration and the shared human email-reply surface.
// Push rows are soft-disabled on unregister and upserted by (platform,token)
// exactly like router.ts. Email reply delegates to agent.EmailReply so the
// same write-first/mock Resend semantics serve CLI and REST.
package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

func (s *Server) handlePush(w http.ResponseWriter, r *http.Request) {
	uid := r.Context().Value(userKey).(string)
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var b struct {
		Platform    string `json:"platform"`
		Token       string `json:"token"`
		AppVersion  string `json:"appVersion"`
		DeviceModel string `json:"deviceModel"`
	}
	if json.NewDecoder(r.Body).Decode(&b) != nil {
		writeErr(w, 400, "invalid body")
		return
	}
	b.Token = strings.TrimSpace(b.Token)
	if r.URL.Path == "/push/register" {
		if b.Platform != "ios" && b.Platform != "android" && b.Platform != "web" {
			writeErr(w, 400, "platform must be ios | android | web")
			return
		}
		if b.Token == "" {
			writeErr(w, 400, "token required")
			return
		}
		if len(b.Token) > 1024 {
			writeErr(w, 400, "token too long")
			return
		}
		var app, model *string
		if b.AppVersion != "" {
			x := b.AppVersion
			if len(x) > 64 {
				x = x[:64]
			}
			app = &x
		}
		if b.DeviceModel != "" {
			x := b.DeviceModel
			if len(x) > 128 {
				x = x[:128]
			}
			model = &x
		}
		_, err := s.Auth.Pool.Exec(r.Context(), `INSERT INTO push_devices(id,user_id,platform,token,app_version,device_model) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(platform,token) DO UPDATE SET user_id=EXCLUDED.user_id,last_seen_at=NOW(),disabled_at=NULL,app_version=COALESCE(EXCLUDED.app_version,push_devices.app_version),device_model=COALESCE(EXCLUDED.device_model,push_devices.device_model)`, `pd-`+shortID(), uid, b.Platform, b.Token, app, model)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	if r.URL.Path == "/push/unregister" {
		if b.Token == "" {
			writeErr(w, 400, "token required")
			return
		}
		_, err := s.Auth.Pool.Exec(r.Context(), `UPDATE push_devices SET disabled_at=NOW() WHERE token=$1 AND user_id=$2 AND disabled_at IS NULL`, b.Token, uid)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	writeErr(w, 404, "not found")
}

func (s *Server) handleEmailReply(w http.ResponseWriter, r *http.Request) {
	uid := r.Context().Value(userKey).(string)
	companyID := r.Header.Get("x-company-id")
	if companyID == "" {
		writeErr(w, 400, "x-company-id required")
		return
	}
	if _, err := s.Auth.ResolveCompany(r.Context(), uid, companyID); err != nil {
		writeErr(w, 403, err.Error())
		return
	}
	messageID := strings.TrimPrefix(r.URL.Path, "/email/reply/")
	if messageID == "" || strings.Contains(messageID, "/") {
		writeErr(w, 404, "not found")
		return
	}
	var b struct {
		Body string `json:"body"`
	}
	if json.NewDecoder(r.Body).Decode(&b) != nil {
		writeErr(w, 400, "invalid body")
		return
	}
	body := strings.TrimSpace(b.Body)
	if body == "" {
		writeErr(w, 400, "body required")
		return
	}
	if s.Agent == nil {
		writeErr(w, 500, "email not configured")
		return
	}
	var convoID string
	if err := s.Auth.Pool.QueryRow(r.Context(), `SELECT conversation_id FROM messages WHERE id=$1 AND company_id=$2`, messageID, companyID).Scan(&convoID); err != nil {
		writeErr(w, 404, "message not found")
		return
	}
	id, seq, status, mock, err := s.Agent.EmailReply(r.Context(), s.Redis, agent.MockEmailSender{}, convoID, companyID, uid, body, false)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"messageId": id, "sequence": seq, "transportStatus": status, "mock": mock})
}
