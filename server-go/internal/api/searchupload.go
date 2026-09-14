// Search and upload REST surfaces. Search keeps the tenant + conversation
// membership gates and excludes machine messages. Uploads preserve the
// MIME allowlist, 25MiB ceiling, base64 fallback, nosniff/attachment
// serving, and never accept text/html.
package api

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/objectstore"
)

type mimeRule struct{ kind, ext string }

var mimePolicy = map[string]mimeRule{
	"image/png": {"img", "png"}, "image/jpeg": {"img", "jpg"}, "image/webp": {"img", "webp"}, "image/gif": {"img", "gif"},
	"application/pdf": {"file", "pdf"}, "application/msword": {"file", "doc"},
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document": {"file", "docx"}, "application/vnd.ms-excel": {"file", "xls"},
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet": {"file", "xlsx"}, "application/vnd.ms-powerpoint": {"file", "ppt"},
	"application/vnd.openxmlformats-officedocument.presentationml.presentation": {"file", "pptx"}, "application/zip": {"file", "zip"},
	"application/x-tar": {"file", "tar"}, "application/gzip": {"file", "gz"}, "text/plain": {"file", "txt"}, "text/markdown": {"file", "md"},
	"text/csv": {"file", "csv"}, "application/json": {"file", "json"}, "application/x-yaml": {"file", "yml"}, "application/x-toml": {"file", "toml"},
	"audio/mpeg": {"file", "mp3"}, "audio/wav": {"file", "wav"}, "video/mp4": {"file", "mp4"}, "video/quicktime": {"file", "mov"},
}

// SearchResult is the four-bucket response consumed by the command palette.
type SearchResult struct {
	Participants []map[string]any `json:"participants"`
	Rooms        []map[string]any `json:"rooms"`
	Groups       []map[string]any `json:"groups"`
	Messages     []map[string]any `json:"messages"`
}

func (s *Server) search(ctx context.Context, companyID, userID, q string) (SearchResult, error) {
	out := SearchResult{Participants: []map[string]any{}, Rooms: []map[string]any{}, Groups: []map[string]any{}, Messages: []map[string]any{}}
	q = strings.TrimSpace(q)
	if q == "" {
		return out, nil
	}
	if len(q) > 200 {
		return out, fmt.Errorf("query too long (max 200 chars)")
	}
	esc := strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_").Replace(q)
	contains := "%" + esc + "%"
	rows, err := s.Auth.Pool.Query(ctx, `SELECT id,kind,name,role,initial,avatar_bg,avatar_url,status,bio FROM participants WHERE company_id=$1 AND departed_at IS NULL AND (name ILIKE $2 ESCAPE '\\' OR role ILIKE $2 ESCAPE '\\' OR id ILIKE $2 ESCAPE '\\') ORDER BY CASE kind WHEN 'agent' THEN 0 ELSE 1 END,name LIMIT 8`, companyID, contains)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var id, kind, name string
		var role, initial, bg, url, status, bio *string
		if err := rows.Scan(&id, &kind, &name, &role, &initial, &bg, &url, &status, &bio); err != nil {
			rows.Close()
			return out, err
		}
		out.Participants = append(out.Participants, map[string]any{"id": id, "kind": kind, "name": name, "role": role, "initial": initial, "avatarBg": bg, "avatarUrl": url, "status": status, "bio": bio})
	}
	rows.Close()
	rows, err = s.Auth.Pool.Query(ctx, `SELECT c.id,c.kind,c.title,c.members,p.name FROM conversations c LEFT JOIN projects p ON p.id=c.project_id WHERE c.company_id=$1 AND c.kind IN ('direct','whisper') AND c.members @> to_jsonb(ARRAY[$2::text]) AND (c.title ILIKE $3 ESCAPE '\\' OR EXISTS(SELECT 1 FROM participants x WHERE x.company_id=$1 AND x.name ILIKE $3 ESCAPE '\\' AND c.members @> to_jsonb(ARRAY[x.id::text]))) ORDER BY c.updated_at DESC LIMIT 8`, companyID, userID, contains)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var id, kind, title string
		var project *string
		var members []string
		if err := rows.Scan(&id, &kind, &title, &members, &project); err != nil {
			rows.Close()
			return out, err
		}
		out.Rooms = append(out.Rooms, map[string]any{"id": id, "kind": kind, "title": title, "members": members, "projectName": project})
	}
	rows.Close()
	rows, err = s.Auth.Pool.Query(ctx, `SELECT c.id,c.kind,c.title,c.members,p.name FROM conversations c LEFT JOIN projects p ON p.id=c.project_id WHERE c.company_id=$1 AND c.kind='group' AND c.members @> to_jsonb(ARRAY[$2::text]) AND (c.title ILIKE $3 ESCAPE '\\' OR c.topic ILIKE $3 ESCAPE '\\') ORDER BY c.updated_at DESC LIMIT 8`, companyID, userID, contains)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var id, kind, title string
		var project *string
		var members []string
		if err := rows.Scan(&id, &kind, &title, &members, &project); err != nil {
			rows.Close()
			return out, err
		}
		out.Groups = append(out.Groups, map[string]any{"id": id, "kind": kind, "title": title, "members": members, "projectName": project})
	}
	rows.Close()
	rows, err = s.Auth.Pool.Query(ctx, `SELECT m.id,m.conversation_id,c.title,c.kind,m.author_id,p.name,m.body,m.created_at FROM messages m JOIN conversations c ON c.id=m.conversation_id LEFT JOIN participants p ON p.id=m.author_id AND p.company_id=c.company_id WHERE c.company_id=$1 AND c.members @> to_jsonb(ARRAY[$2::text]) AND m.kind='text' AND m.body ILIKE $3 ESCAPE '\\' ORDER BY m.created_at DESC LIMIT 15`, companyID, userID, contains)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var id, cid, title, kind, author, name, body string
		var created time.Time
		if err := rows.Scan(&id, &cid, &title, &kind, &author, &name, &body, &created); err != nil {
			rows.Close()
			return out, err
		}
		out.Messages = append(out.Messages, map[string]any{"id": id, "conversationId": cid, "conversationTitle": title, "conversationKind": kind, "authorId": author, "authorName": name, "snippet": searchSnippet(body, q), "createdAt": created.Format(time.RFC3339)})
	}
	rows.Close()
	return out, nil
}
func nullableString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
func searchSnippet(body, q string) string {
	idx := strings.Index(strings.ToLower(body), strings.ToLower(q))
	if idx < 0 {
		if len(body) > 120 {
			return body[:120] + "…"
		}
		return body
	}
	start := idx - 40
	if start < 0 {
		start = 0
	}
	end := idx + len(q) + 80
	if end > len(body) {
		end = len(body)
	}
	p := ""
	if start > 0 {
		p = "…"
	}
	if end < len(body) {
		body = body[:end] + "…"
	}
	return p + body[start:]
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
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
	result, err := s.search(r.Context(), companyID, userID, r.URL.Query().Get("q"))
	if err != nil {
		if strings.Contains(err.Error(), "too long") {
			writeErr(w, 400, err.Error())
		} else {
			writeErr(w, 500, err.Error())
		}
		return
	}
	writeJSON(w, 200, result)
}

func randomUploadKey(ext string) string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:]) + "." + ext
}
func (s *Server) handleUploadCapabilities(w http.ResponseWriter, r *http.Request) {
	// mode mirrors storage.ts buildStorage: all R2_* env vars present →
	// 'r2' (browser PUTs presigned directly), otherwise local disk.
	mode := "local"
	presign := false
	if objectstore.LoadR2() != nil {
		mode = "r2"
		presign = true
	}
	writeJSON(w, 200, map[string]any{"mode": mode, "presignSupported": presign, "maxBytes": objectstore.MaxAttachmentBytes, "allowedMimes": mimeKeys()})
}
func mimeKeys() []string {
	out := make([]string, 0, len(mimePolicy))
	for k := range mimePolicy {
		out = append(out, k)
	}
	return out
}
func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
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
	var b struct {
		Name       string `json:"name"`
		Mime       string `json:"mime"`
		DataBase64 string `json:"dataBase64"`
	}
	if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
		writeErr(w, 400, "invalid body")
		return
	}
	b.Name = strings.TrimSpace(b.Name)
	b.Mime = strings.ToLower(strings.TrimSpace(b.Mime))
	if b.Name == "" || b.Mime == "" || b.DataBase64 == "" {
		writeErr(w, 400, "name, mime, dataBase64 are required")
		return
	}
	rule, ok := mimePolicy[b.Mime]
	if !ok {
		writeErr(w, 415, "mime not allowed: "+b.Mime)
		return
	}
	data, err := base64.StdEncoding.DecodeString(b.DataBase64)
	if err != nil {
		writeErr(w, 400, "invalid base64")
		return
	}
	if len(data) == 0 || len(data) > objectstore.MaxAttachmentBytes {
		writeErr(w, 413, "size out of range")
		return
	}
	if err := os.MkdirAll(objectstore.UploadDir(), 0755); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	key := randomUploadKey(rule.ext)
	if err := os.WriteFile(filepath.Join(objectstore.UploadDir(), key), data, 0644); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"url": "/uploads/" + key, "key": key, "name": b.Name, "mime": b.Mime, "size": len(data), "kind": rule.kind})
}
func (s *Server) handleUploadPresign(w http.ResponseWriter, r *http.Request) {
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
	// Node checks storage.mode before touching the body: local mode → 501
	// regardless of payload shape (router.ts:440).
	if objectstore.LoadR2() == nil {
		writeErr(w, 501, "presign not available in local mode — POST /uploads instead")
		return
	}
	var b struct {
		Name string `json:"name"`
		Mime string `json:"mime"`
		Size int    `json:"size"`
	}
	if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
		writeErr(w, 400, "invalid body")
		return
	}
	b.Name = strings.TrimSpace(b.Name)
	b.Mime = strings.ToLower(strings.TrimSpace(b.Mime))
	if b.Name == "" || b.Mime == "" {
		writeErr(w, 400, "name + mime required")
		return
	}
	rule, ok := mimePolicy[b.Mime]
	if !ok {
		writeErr(w, 415, "mime not allowed: "+b.Mime)
		return
	}
	if b.Size <= 0 || b.Size > objectstore.MaxAttachmentBytes {
		writeErr(w, 413, fmt.Sprintf("size out of range (got %d, max %d)", b.Size, objectstore.MaxAttachmentBytes))
		return
	}
	cfg := objectstore.LoadR2()
	key := randomUploadKey(rule.ext)
	uploadURL, err := cfg.PresignPut(key, strings.ToLower(b.Mime), 15*time.Minute)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"uploadUrl": uploadURL, "publicUrl": "/uploads/" + key, "key": key,
		"name": b.Name, "mime": strings.ToLower(b.Mime), "size": b.Size, "kind": rule.kind,
	})
}

func (s *Server) handleUploadRefreshURL(w http.ResponseWriter, r *http.Request) {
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
	var b struct {
		URL string `json:"url"`
		Key string `json:"key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
		writeErr(w, 400, "invalid body")
		return
	}
	b.URL = strings.TrimSpace(b.URL)
	b.Key = strings.TrimSpace(b.Key)
	key := strings.TrimSpace(b.Key)
	if key == "" && b.URL != "" {
		// Best-effort extract /uploads/<key> from the public URL.
		if idx := strings.Index(b.URL, "/uploads/"); idx >= 0 {
			key = strings.TrimSpace(b.URL[idx+len("/uploads/"):])
		}
	}
	if key == "" || strings.Contains(key, "/") || strings.Contains(key, "..") {
		writeErr(w, 400, "not a Cgpool storage URL")
		return
	}
	writeJSON(w, 200, map[string]any{"key": key, "url": "/uploads/" + key})
}
func (s *Server) handleUploadFile(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimPrefix(r.URL.Path, "/uploads/")
	if key == "" || strings.Contains(key, "/") || strings.Contains(key, "..") || strings.ContainsAny(key, "\\\x00") {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(filepath.Join(objectstore.UploadDir(), key))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", "attachment; filename=\""+filepath.Base(key)+"\"")
	http.ServeContent(w, r, key, time.Time{}, f)
}
