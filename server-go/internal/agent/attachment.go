// Attachment materialization: workspace files → real stored attachments
// (saveTextAttachment/saveBytesAttachment parity, server/src/agents/
// cli.ts:3425) or → pinned Document cards for md/txt (the frontend's
// doc_<id> body-token flow). Only UTF-8 text is reliable here — FUSE
// ws.writeFile transfers string(content) — so binary workspace files
// are out of scope by design.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/cuczhangyi/go-cumora/server-go/internal/document"
	"github.com/cuczhangyi/go-cumora/server-go/internal/objectstore"
)

// AttachmentUploader is the object-storage seam (injected via
// SetAttachmentUploader; nil → materializing commands fail with a
// clear error instead of writing url:"" placeholder rows).
type AttachmentUploader interface {
	Put(ctx context.Context, data []byte, ext, mime string) (url, key string, err error)
}

func (s *Store) SetAttachmentUploader(u AttachmentUploader) { s.attach = u }

// ValidateWorkspacePath rejects empty/absolute/traversal paths so a
// --attach argument can only address files inside the agent's own
// workspace.
func ValidateWorkspacePath(p string) error {
	p = strings.TrimSpace(p)
	if p == "" {
		return errors.New("empty workspace path")
	}
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "\\") {
		return errors.New("workspace path must be relative")
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("invalid workspace path %q", p)
		}
	}
	return nil
}

// workspaceExt returns the lowercased extension without the dot.
func workspaceExt(p string) string {
	return strings.ToLower(strings.TrimPrefix(filepath.Ext(p), "."))
}

// wsMimeByExt mirrors Node saveTextAttachment's ext→mime sniff
// (cli.ts:3428-3443).
var wsMimeByExt = map[string]string{
	"md": "text/markdown", "json": "application/json", "csv": "text/csv",
	"yml": "application/yaml", "yaml": "application/yaml", "toml": "text/toml",
	"txt": "text/plain", "pdf": "application/pdf", "png": "image/png",
	"jpg": "image/jpeg", "jpeg": "image/jpeg", "webp": "image/webp",
	"svg": "image/svg+xml", "gif": "image/gif", "mp3": "audio/mpeg",
	"mp4": "video/mp4", "zip": "application/zip",
}

// wsKindByExt: the frontend img/pdf kinds (everything else renders as
// a generic downloadable file card).
var wsKindByExt = map[string]string{
	"png": "img", "jpg": "img", "jpeg": "img", "webp": "img", "gif": "img",
	"pdf": "pdf",
}

func mimeForExt(ext string) string {
	if m, ok := wsMimeByExt[ext]; ok {
		return m
	}
	return "application/octet-stream"
}

func kindFor(filename, mime string) string {
	if k, ok := wsKindByExt[workspaceExt(filename)]; ok {
		return k
	}
	switch {
	case strings.HasPrefix(mime, "image/"):
		return "img"
	case mime == "application/pdf":
		return "pdf"
	}
	return "file"
}

// docableExt reports whether a workspace file should surface as a
// pinned Document card (body doc_<id> token) instead of an object
// storage attachment: prose formats the in-app reader renders well.
func docableExt(ext string) bool {
	switch ext {
	case "md", "markdown", "txt":
		return true
	}
	return false
}

// materializeBytes uploads data and builds the ApiAttachment map
// (Node parity shape: url/key/name/kind/mime/size). mimeHint wins over
// the ext sniff (--attach-bytes --bytes-mime parity).
func materializeBytes(ctx context.Context, s *Store, data []byte, filename, mimeHint string) (map[string]any, error) {
	if s.attach == nil {
		return nil, errors.New("attachment storage is not configured on this host")
	}
	if len(data) == 0 {
		return nil, errors.New("empty attachment")
	}
	if len(data) > objectstore.MaxAttachmentBytes {
		return nil, fmt.Errorf("attachment too large: %d bytes (max %d)", len(data), objectstore.MaxAttachmentBytes)
	}
	ext := workspaceExt(filename)
	if ext == "" {
		ext = "bin"
	}
	mime := mimeHint
	if mime == "" {
		mime = mimeForExt(ext)
	}
	url, key, err := s.attach.Put(ctx, data, ext, mime)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"url": url, "key": key, "name": filename,
		"kind": kindFor(filename, mime), "mime": mime, "size": len(data),
	}, nil
}

// MaterializeWorkspaceAttachment reads an agent_workspace file and
// stores it as a real attachment (url/key/mime/size set — the frontend
// AttachmentCard only renders download/inline when url is non-empty).
func (s *Store) MaterializeWorkspaceAttachment(ctx context.Context, agentID, wsPath string) (map[string]any, error) {
	if err := ValidateWorkspacePath(wsPath); err != nil {
		return nil, err
	}
	body, err := s.WorkspaceRead(ctx, agentID, wsPath)
	if err != nil {
		return nil, fmt.Errorf("workspace read %q: %w", wsPath, err)
	}
	return materializeBytes(ctx, s, []byte(body), filepath.Base(wsPath), "")
}

// createWorkspaceDoc materializes a workspace md/txt file as a Document
// pinned to the reply's conversation and returns its doc id. The caller
// appends the id to the reply body — the frontend's
// artifactRefsForMessage picks it up and renders the DOCUMENT card
// (Message.tsx:570). Seeding is DocCreate parity: line-per-append ops
// into the room's default fragment + document.created publish.
func createWorkspaceDoc(ctx context.Context, env *CliEnv, convoID, wsPath string) (string, error) {
	if err := ValidateWorkspacePath(wsPath); err != nil {
		return "", err
	}
	body, err := env.Store.WorkspaceRead(ctx, env.AgentID, wsPath)
	if err != nil {
		return "", fmt.Errorf("workspace read %q: %w", wsPath, err)
	}
	title := strings.TrimSpace(strings.TrimSuffix(filepath.Base(wsPath), filepath.Ext(wsPath)))
	if title == "" {
		title = "Untitled"
	}
	// Racing-duplicate guard: an agent that fires the same reply twice in
	// parallel (duplicated tool call) reaches this before the message-
	// level monologue gate rejects the siblings — reuse a doc with the
	// same author+title created in the last 60s instead of pinning N
	// identical copies.
	var existing string
	if err := env.Store.Pool.QueryRow(ctx, `
		SELECT id FROM documents
		 WHERE company_id=$1 AND created_by=$2 AND title=$3
		   AND created_at > NOW() - INTERVAL '60 seconds'
		 ORDER BY created_at DESC LIMIT 1`,
		env.CompanyID, env.AgentID, title[:min200(title)]).Scan(&existing); err == nil {
		return existing, nil
	}
	docID := "doc_" + shortID()
	if _, err := env.Store.Pool.Exec(ctx,
		`INSERT INTO documents (id, company_id, title, created_by, conversation_id) VALUES ($1,$2,$3,$4,$5)`,
		docID, env.CompanyID, title[:min200(title)], env.AgentID, convoID); err != nil {
		return "", err
	}
	if strings.TrimSpace(body) != "" && env.DocRooms != nil {
		var ops []document.AgentEditOp
		for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
			if strings.TrimSpace(line) != "" {
				ops = append(ops, document.AgentEditOp{Kind: "append", Text: strings.TrimSpace(line)})
			}
		}
		if len(ops) > 0 {
			if _, err := env.DocRooms.ApplyAgentEdit(ctx, docID, env.AgentID, ops); err != nil {
				return "", err
			}
		}
	}
	payload, _ := json.Marshal(map[string]any{
		"type": "doc.changed", "kind": "document.created",
		"companyId": env.CompanyID, "documentId": docID, "actorId": env.AgentID,
	})
	_ = env.Redis.Publish(ctx, "cumora:docs", string(payload))
	return docID, nil
}
