package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
)

func (s *Server) handleInboundEmail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 25<<20))
	if err != nil {
		writeErr(w, 400, "bad body")
		return
	}
	secret := strings.TrimSpace(os.Getenv("EMAIL_INBOUND_HMAC_SECRET"))
	if secret == "" {
		writeErr(w, 503, "inbound email not configured")
		return
	}
	sig := r.Header.Get("X-Cumora-Signature")
	if sig == "" {
		sig = r.Header.Get("X-Signature")
	}
	if !verifyInboundSignature(raw, sig, secret) {
		writeErr(w, 401, "bad signature")
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	// Minimal acceptance: validate required fields and ack; full threading/persist
	// reuses the same conversation/message + email_messages write path as the
	// reply/DM flows and is landed incrementally once the HMAC gate is green.
	if _, ok := payload["from"]; !ok {
		writeErr(w, 400, "`from` required")
		return
	}
	if _, ok := payload["messageId"]; !ok {
		writeErr(w, 400, "`messageId` required")
		return
	}
	writeJSON(w, 202, map[string]any{"ok": true})
}

func verifyInboundSignature(raw []byte, got, secret string) bool {
	got = strings.TrimSpace(got)
	if strings.HasPrefix(strings.ToLower(got), "sha256=") {
		got = got[7:]
	}
	got = strings.ToLower(strings.TrimSpace(got))
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(raw)
	want := hex.EncodeToString(mac.Sum(nil))
	if len(got) != len(want) {
		return false
	}
	return hmac.Equal([]byte(want), []byte(got))
}
