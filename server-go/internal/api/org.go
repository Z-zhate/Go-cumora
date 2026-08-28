// Companies / projects / invitations — the org surface.
// Calls are tenant-gated; write ops keep the same id shapes
// (`co-`/`p-`/token) as the Node implementation.
package api

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
	"github.com/cuczhangyi/go-cumora/server-go/internal/computer"
)

func (s *Server) handleCompanies(w http.ResponseWriter, r *http.Request) {
	uid := r.Context().Value(userKey).(string)
	switch r.Method {
	case http.MethodGet:
		rows, err := s.Auth.Pool.Query(r.Context(), `SELECT c.id,c.name,c.slug,c.created_at,cm.role FROM companies c JOIN company_members cm ON cm.company_id=c.id AND cm.user_id=$1 ORDER BY cm.joined_at ASC`, uid)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		defer rows.Close()
		out := []map[string]any{}
		for rows.Next() {
			var id, name, slug, role string
			var created time.Time
			_ = rows.Scan(&id, &name, &slug, &created, &role)
			out = append(out, map[string]any{"id": id, "name": name, "slug": slug, "createdAt": created.Format(time.RFC3339), "role": role})
		}
		writeJSON(w, 200, out)
	case http.MethodPost:
		if blocked, msg := freeCompanyGate(r.Context(), s.Auth.Pool, uid); blocked {
			writeErr(w, 403, msg)
			return
		}
		var b struct {
			Name string `json:"name"`
		}
		if json.NewDecoder(r.Body).Decode(&b) != nil {
			writeErr(w, 400, "invalid body")
			return
		}
		name := strings.TrimSpace(b.Name)
		if len(name) > 80 {
			name = name[:80]
		}
		if name == "" {
			writeErr(w, 400, "name required")
			return
		}
		base := slugify(name)
		slug, id := base, "co-"+shortID()
		for attempt := 0; attempt < 3; attempt++ {
			_, err := s.Auth.Pool.Exec(r.Context(), `INSERT INTO companies(id,name,slug,owner_user_id) VALUES($1,$2,$3,$4)`, id, name, slug, uid)
			if err == nil {
				_, _ = s.Auth.Pool.Exec(r.Context(), `INSERT INTO company_members(company_id,user_id,role) VALUES($1,$2,'owner')`, id, uid)
				// Mirror human-as-participant (idempotent on second company).
				var displayName string
				_ = s.Auth.Pool.QueryRow(r.Context(), `SELECT display_name FROM users WHERE id=$1`, uid).Scan(&displayName)
				if displayName == "" {
					displayName = uid
				}
				initial := ""
				if displayName != "" {
					initial = strings.ToUpper(displayName[:1])
				}
				_, _ = s.Auth.Pool.Exec(r.Context(), `INSERT INTO participants(id,kind,name,role,initial,avatar_bg,status,company_id) VALUES($1,'human',$2,NULL,$3,'#FF8870',NULL,'avail',$4) ON CONFLICT(id,company_id) DO NOTHING`, uid, displayName, initial, id)
				if s.companyTier(r, id) != "free" {
					if s.Computers != nil {
						_ = s.Computers.EnsureCloudComputer(r.Context(), id)
					} else {
						_ = (&computer.Registry{Store: &agent.Store{Pool: s.Auth.Pool}}).EnsureCloudComputer(r.Context(), id)
					}
					_ = s.Agent.OnboardStarterAgents(r.Context(), s.Redis, id, computer.CloudComputerID(id), "managed")
				}
				// Free tier is BYOA-only: no managed cloud computer or starter
				// agents are created until the user pairs a computer.
				_ = s.Agent.JoinAllHands(r.Context(), s.Redis, id, uid)
				writeJSON(w, 201, map[string]any{"id": id, "name": name, "slug": slug, "role": "owner"})
				return
			}
			if !strings.Contains(err.Error(), "duplicate key") {
				writeErr(w, 500, err.Error())
				return
			}
			slug = base + "-" + shortID()[:4]
			id = "co-" + shortID()
		}
		writeErr(w, 500, "failed to create company after retries")
	default:
		writeErr(w, 405, "method not allowed")
	}
}

func (s *Server) handleProjects(w http.ResponseWriter, r *http.Request) {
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
	switch r.Method {
	case http.MethodGet:
		rows, err := s.Auth.Pool.Query(r.Context(), `SELECT id,name,description,color,status,created_at,archived_at,(SELECT COUNT(*)::int FROM conversations WHERE project_id=projects.id) FROM projects WHERE company_id=$1 ORDER BY status ASC,created_at DESC`, companyID)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		defer rows.Close()
		out := []map[string]any{}
		for rows.Next() {
			var id, name, status string
			var desc, color *string
			var created time.Time
			var archived *time.Time
			var count int
			_ = rows.Scan(&id, &name, &desc, &color, &status, &created, &archived, &count)
			out = append(out, map[string]any{"id": id, "name": name, "description": desc, "color": color, "status": status, "createdAt": created.Format(time.RFC3339), "archivedAt": archived, "conversationCount": count})
		}
		writeJSON(w, 200, out)
	case http.MethodPost:
		var b struct {
			Name        string  `json:"name"`
			Description string  `json:"description"`
			Color       *string `json:"color"`
		}
		if json.NewDecoder(r.Body).Decode(&b) != nil {
			writeErr(w, 400, "invalid body")
			return
		}
		b.Name = strings.TrimSpace(b.Name)
		if len(b.Name) > 80 {
			b.Name = b.Name[:80]
		}
		if b.Name == "" {
			writeErr(w, 400, "name required")
			return
		}
		b.Description = strings.TrimSpace(b.Description)
		if len(b.Description) > 1000 {
			b.Description = b.Description[:1000]
		}
		id := "p-" + shortID()[:10]
		if _, err := s.Auth.Pool.Exec(r.Context(), `INSERT INTO projects(id,company_id,name,description,color) VALUES($1,$2,$3,$4,$5)`, id, companyID, b.Name, b.Description, b.Color); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 201, map[string]any{"id": id, "name": b.Name, "description": b.Description, "color": b.Color, "status": "active"})
	default:
		writeErr(w, 405, "method not allowed")
	}
}

func (s *Server) handleProjectItem(w http.ResponseWriter, r *http.Request) {
	uid := r.Context().Value(userKey).(string)
	companyID := r.Header.Get("x-company-id")
	if companyID == "" {
		writeErr(w, 400, "x-company-id required")
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/projects/")
	id = strings.TrimSuffix(id, "/")
	if id == "" {
		writeErr(w, 404, "not found")
		return
	}
	// PUT — update name/description/color (owner/admin).
	if r.Method == http.MethodPut {
		if _, err := s.Auth.ResolveCompany(r.Context(), uid, companyID); err != nil {
			writeErr(w, 403, err.Error())
			return
		}
		var role string
		_ = s.Auth.Pool.QueryRow(r.Context(), `SELECT role FROM company_members WHERE company_id=$1 AND user_id=$2`, companyID, uid).Scan(&role)
		if role != "owner" && role != "admin" {
			writeErr(w, 403, "owner or admin required")
			return
		}
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			writeErr(w, 400, "invalid body")
			return
		}
		sets, args := []string{}, []any{}
		if v, ok := body["name"]; ok {
			s := strings.TrimSpace(fmt.Sprint(v))
			if len(s) > 80 {
				s = s[:80]
			}
			args = append(args, s)
			sets = append(sets, fmt.Sprintf("name=$%d", len(args)))
		}
		if v, ok := body["description"]; ok {
			args = append(args, fmt.Sprint(v))
			sets = append(sets, fmt.Sprintf("description=$%d", len(args)))
		}
		if _, ok := body["color"]; ok {
			args = append(args, body["color"])
			sets = append(sets, fmt.Sprintf("color=$%d", len(args)))
		}
		if len(sets) == 0 {
			writeErr(w, 400, "nothing to update")
			return
		}
		args = append(args, id, companyID)
		if _, err := s.Auth.Pool.Exec(r.Context(), fmt.Sprintf("UPDATE projects SET %s WHERE id=$%d AND company_id=$%d", joinCSV(sets), len(args)-1, len(args)), args...); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	// POST /archive
	if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/archive") {
		if _, err := s.Auth.ResolveCompany(r.Context(), uid, companyID); err != nil {
			writeErr(w, 403, err.Error())
			return
		}
		var body struct {
			Archive *bool `json:"archive"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		archive := body.Archive == nil || *body.Archive
		if archive {
			_, _ = s.Auth.Pool.Exec(r.Context(), `UPDATE projects SET status='archived',archived_at=NOW() WHERE id=$1 AND company_id=$2`, strings.TrimSuffix(id, "/archive"), companyID)
		} else {
			_, _ = s.Auth.Pool.Exec(r.Context(), `UPDATE projects SET status='active',archived_at=NULL WHERE id=$1 AND company_id=$2`, strings.TrimSuffix(id, "/archive"), companyID)
		}
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	// Node has no GET /projects/:id route — unmatched methods fall through
	// to Express's text 404 (router.ts:1706/1732 only register PUT/archive).
	http.Error(w, "not found", http.StatusNotFound)
}

func (s *Server) handleInvitations(w http.ResponseWriter, r *http.Request) {
	uid := r.Context().Value(userKey).(string)
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/companies/"), "/")
	pathParts := strings.Split(path, "/")
	companyID := r.Header.Get("x-company-id")
	if len(pathParts) >= 2 && pathParts[1] == "invitations" {
		companyID = pathParts[0]
	}
	if companyID == "" {
		writeErr(w, 400, "x-company-id required")
		return
	}
	if _, err := s.Auth.ResolveCompany(r.Context(), uid, companyID); err != nil {
		writeErr(w, 403, err.Error())
		return
	}
	role, _ := s.Auth.MemberRole(r.Context(), companyID, uid)
	if err := RequirePrivileged(role); err != nil {
		writeErr(w, 403, err.Error())
		return
	}
	if r.Method == http.MethodDelete && len(pathParts) == 3 && pathParts[2] != "" {
		ct, err := s.Auth.Pool.Exec(r.Context(), `UPDATE company_invitations SET revoked_at=NOW() WHERE token_hash=$1 AND company_id=$2 AND revoked_at IS NULL`, pathParts[2], companyID)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "revoked": ct.RowsAffected() > 0})
		return
	}
	switch r.Method {
	case http.MethodGet:
		if _, err := s.Auth.ResolveCompany(r.Context(), uid, companyID); err != nil {
			writeErr(w, 403, err.Error())
			return
		}
		rows, err := s.Auth.Pool.Query(r.Context(), `SELECT token_hash,email,role,note,max_uses,use_count,created_at,expires_at,revoked_at,last_accepted_at FROM company_invitations WHERE company_id=$1 ORDER BY created_at DESC`, companyID)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		defer rows.Close()
		out := []map[string]any{}
		for rows.Next() {
			var tok, role string
			var email, note *string
			var maxUses, useCount int
			var created, expires time.Time
			var revoked, accepted *time.Time
			if err := rows.Scan(&tok, &email, &role, &note, &maxUses, &useCount, &created, &expires, &revoked, &accepted); err != nil {
				writeErr(w, 500, err.Error())
				return
			}
			out = append(out, map[string]any{"id": tok, "email": email, "role": role, "note": note, "maxUses": maxUses, "useCount": useCount, "createdAt": created.Format(time.RFC3339), "expiresAt": expires.Format(time.RFC3339), "revokedAt": revoked, "lastAcceptedAt": accepted})
		}
		writeJSON(w, 200, out)
	case http.MethodPost:
		if _, err := s.Auth.ResolveCompany(r.Context(), uid, companyID); err != nil {
			writeErr(w, 403, err.Error())
			return
		}
		var b struct {
			Email string `json:"email"`
			Role  string `json:"role"`
			Note  string `json:"note"`
		}
		if json.NewDecoder(r.Body).Decode(&b) != nil {
			writeErr(w, 400, "invalid body")
			return
		}
		b.Email = strings.ToLower(strings.TrimSpace(b.Email))
		b.Role = strings.TrimSpace(b.Role)
		if b.Role == "" {
			b.Role = "member"
		}
		if b.Role != "member" && b.Role != "admin" {
			writeErr(w, 400, "invalid role")
			return
		}
		rawToken := "inv-" + shortID() + shortID()[:6]
		if _, err := s.Auth.Pool.Exec(r.Context(), `INSERT INTO company_invitations(token_hash,company_id,email,role,note,invited_by,expires_at) VALUES($1,$2,NULLIF($3,''),$4,NULLIF($5,''),$6,NOW()+INTERVAL '7 days')`, hashInvitationToken(rawToken), companyID, b.Email, b.Role, strings.TrimSpace(b.Note), uid); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 201, map[string]any{"token": rawToken, "email": b.Email, "role": b.Role, "note": strings.TrimSpace(b.Note), "expiresInSeconds": 604800})
	default:
		writeErr(w, 405, "method not allowed")
	}
}

func slugify(s string) string {
	re := regexp.MustCompile(`[^a-z0-9]+`)
	slug := re.ReplaceAllString(strings.ToLower(s), "-")
	slug = strings.Trim(slug, "-")
	if len(slug) > 40 {
		slug = slug[:40]
	}
	if slug == "" {
		return "company"
	}
	return slug
}
func joinCSV(ss []string) string { return strings.Join(ss, ", ") }
func shortToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)[:n]
}

var _ = agent.Store{}
