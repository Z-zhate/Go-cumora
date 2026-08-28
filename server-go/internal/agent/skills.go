// cumora skills — per-agent skill files under agent_workspace
// (cli.ts cmdSkills + skills.ts parity): list (frontmatter-parsed),
// read (SKILL.md or bundled sub-file), create (validated name +
// template scaffold).
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var skillNameRe = regexp.MustCompile(`^[a-z0-9-]+$`)

// ValidateSkillName mirrors skills.ts validateSkillName; returns the
// error text or "" when valid.
func ValidateSkillName(name string) string {
	if name == "" {
		return "name required"
	}
	if len(name) < 1 || len(name) > 64 {
		return "name length must be 1–64 characters"
	}
	if !skillNameRe.MatchString(name) {
		return "name may only contain lowercase a-z, 0-9, and hyphens"
	}
	if strings.HasPrefix(name, "-") || strings.HasSuffix(name, "-") {
		return "name may not start or end with a hyphen"
	}
	if strings.Contains(name, "--") {
		return "name may not contain consecutive hyphens"
	}
	return ""
}

// SkillIndexEntry is the listed skill.
type SkillIndexEntry struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
}

// SkillFiles returns the agent's SKILL.md files, path-ascending.
func (s *Store) SkillFiles(ctx context.Context, agentID string) ([]SkillFileRow, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT path, body FROM agent_workspace
		 WHERE agent_id = $1 AND path LIKE 'skills/%/SKILL.md'
		 ORDER BY path ASC`, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SkillFileRow
	for rows.Next() {
		var r SkillFileRow
		if err := rows.Scan(&r.Path, &r.Body); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SkillFileRow is one skill file.
type SkillFileRow struct {
	Path string
	Body string
}

// ParseSkillFrontmatter extracts name/description from a SKILL.md
// frontmatter block (best-effort; malformed files are skipped like the
// Node loader).
func ParseSkillFrontmatter(body string) (name, description string, ok bool) {
	if !strings.HasPrefix(body, "---\n") {
		return "", "", false
	}
	rest := body[4:]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return "", "", false
	}
	for _, line := range strings.Split(rest[:end], "\n") {
		switch {
		case strings.HasPrefix(line, "name:"):
			name = strings.TrimSpace(strings.TrimPrefix(line, "name:"))
		case strings.HasPrefix(line, "description:"):
			description = strings.TrimSpace(strings.TrimPrefix(line, "description:"))
		}
	}
	return name, description, name != ""
}

// SkillList renders the skill index (text or JSON).
func SkillList(ctx context.Context, s *Store, agentID string, asJSON bool) (string, error) {
	files, err := s.SkillFiles(ctx, agentID)
	if err != nil {
		return "", err
	}
	skills := []SkillIndexEntry{}
	for _, f := range files {
		name, desc, ok := ParseSkillFrontmatter(f.Body)
		if !ok {
			continue // malformed SKILL.md — skipped
		}
		skills = append(skills, SkillIndexEntry{Name: name, Description: desc, Path: f.Path})
	}
	if asJSON {
		out, err := json.MarshalIndent(skills, "", "  ")
		if err != nil {
			return "", err
		}
		return string(out), nil
	}
	if len(skills) == 0 {
		return "(no skills installed — use `cumora skills create <name> \"<description>\"` to scaffold one)", nil
	}
	var b strings.Builder
	for i, sk := range skills {
		if i > 0 {
			b.WriteString("\n\n")
		}
		fmt.Fprintf(&b, "  %s\n    %s\n    → cumora skills read %s", sk.Name, sk.Description, sk.Name)
	}
	return b.String(), nil
}

// SkillRead loads the SKILL.md entry-point or a bundled sub-file.
func (s *Store) SkillRead(ctx context.Context, agentID, name, subPath string) (string, error) {
	fullPath := "skills/" + name + "/SKILL.md"
	if subPath != "" {
		fullPath = "skills/" + name + "/" + subPath
	}
	var body string
	err := s.Pool.QueryRow(ctx,
		`SELECT body FROM agent_workspace WHERE agent_id = $1 AND path = $2 LIMIT 1`,
		agentID, fullPath).Scan(&body)
	if err != nil {
		if err.Error() == "no rows in result set" {
			return "", fmt.Errorf("no such file: %s", fullPath)
		}
		return "", err
	}
	return body, nil
}

// SkillCreate scaffolds a new skill (validated name + template).
func (s *Store) SkillCreate(ctx context.Context, agentID, companyID, name, description string) (string, error) {
	if err := ValidateSkillName(name); err != "" {
		return "", fmt.Errorf("%s", err)
	}
	if len(description) > 1024 {
		return "", fmt.Errorf("description must be ≤ 1024 characters")
	}
	path := "skills/" + name + "/SKILL.md"
	var existing string
	err := s.Pool.QueryRow(ctx,
		`SELECT path FROM agent_workspace WHERE agent_id = $1 AND path = $2 LIMIT 1`,
		agentID, path).Scan(&existing)
	if err == nil {
		return "", fmt.Errorf("skill %q already exists — use `cumora workspace edit %s` to modify it, or `cumora skills delete %s` first", name, path, name)
	}
	if err.Error() != "no rows in result set" {
		return "", err
	}
	body := fmt.Sprintf(`---
name: %s
description: %s
---

# %s

_Write the skill instructions here. Recommended sections: overview,
step-by-step, examples, edge cases. Keep this file under ~500 lines —
move long reference material into `+"`references/`"+` files and load them
on demand via `+"`cumora skills read %s references/<file>`"+`._
`, name, description, name, name)
	_, err = s.Pool.Exec(ctx, `
		INSERT INTO agent_workspace (agent_id, path, body, company_id, updated_at)
		VALUES ($1, $2, $3, $4, NOW())`,
		agentID, path, body, companyID)
	if err != nil {
		return "", err
	}
	return path, nil
}

func (s *Store) SkillDelete(ctx context.Context, agentID, name string) (int64, error) {
	if err := ValidateSkillName(name); err != "" {
		return 0, fmt.Errorf("%s", err)
	}
	res, err := s.Pool.Exec(ctx, `DELETE FROM agent_workspace WHERE agent_id=$1 AND (path=$2 OR path LIKE $3)`, agentID, "skills/"+name+"/SKILL.md", "skills/"+name+"/%")
	if err != nil {
		return 0, err
	}
	if res.RowsAffected() == 0 {
		return 0, fmt.Errorf("no such skill: %s", name)
	}
	return res.RowsAffected(), nil
}

type SkillHubSearchHit struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Version     string `json:"version,omitempty"`
	Author      string `json:"author,omitempty"`
	InstallURL  string `json:"install_url,omitempty"`
}

type SkillManifestFile struct {
	Path string `json:"path"`
	Body string `json:"body"`
}
type SkillManifest struct {
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Version     string              `json:"version,omitempty"`
	Author      string              `json:"author,omitempty"`
	Files       []SkillManifestFile `json:"files"`
}

var skillHubHTTP = &http.Client{Timeout: 10 * time.Second}

func SkillHubSearch(ctx context.Context, query, hubURL string) ([]SkillHubSearchHit, error) {
	if strings.TrimSpace(hubURL) == "" {
		return nil, fmt.Errorf("SkillHub URL not configured — set SKILLHUB_URL on the server")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(hubURL, "/")+"/search?q="+url.QueryEscape(query), nil)
	if err != nil {
		return nil, err
	}
	resp, err := skillHubHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("hub search failed: HTTP %d", resp.StatusCode)
	}
	var out []SkillHubSearchHit
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("hub search returned non-array: %w", err)
	}
	return out, nil
}

func FetchSkillManifest(ctx context.Context, idOrURL, hubURL string) (*SkillManifest, error) {
	target := idOrURL
	if !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") {
		if strings.TrimSpace(hubURL) == "" {
			return nil, fmt.Errorf("SkillHub URL not configured — set SKILLHUB_URL or pass a full install URL")
		}
		target = strings.TrimRight(hubURL, "/") + "/skills/" + url.PathEscape(idOrURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	resp, err := skillHubHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("hub install failed: HTTP %d", resp.StatusCode)
	}
	var m SkillManifest
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		return nil, err
	}
	if m.Name == "" || m.Description == "" || len(m.Files) == 0 {
		return nil, fmt.Errorf("manifest missing required fields (name, description, files[])")
	}
	return &m, nil
}

func (s *Store) SkillInstall(ctx context.Context, agentID, idOrURL, hubURL string) (string, int, error) {
	m, err := FetchSkillManifest(ctx, idOrURL, hubURL)
	if err != nil {
		return "", 0, err
	}
	if errText := ValidateSkillName(m.Name); errText != "" {
		return "", 0, fmt.Errorf("skill name invalid: %s", errText)
	}
	if len(m.Description) > 1024 {
		return "", 0, fmt.Errorf("description must be 1–1024 chars")
	}
	if len(m.Files) == 0 || len(m.Files) > 100 {
		return "", 0, fmt.Errorf("manifest file count must be 1–100")
	}
	hasRoot := false
	for _, f := range m.Files {
		if f.Path == "SKILL.md" {
			hasRoot = true
		}
		if f.Path == "" || len(f.Path) > 200 || strings.HasPrefix(f.Path, "/") || strings.Contains(f.Path, "..") || strings.ContainsAny(f.Path, `\:*?<>":|`) {
			return "", 0, fmt.Errorf("unsafe path: %s", f.Path)
		}
		if len([]byte(f.Body)) > 256*1024 {
			return "", 0, fmt.Errorf("file %s > 262144 bytes", f.Path)
		}
	}
	if !hasRoot {
		return "", 0, fmt.Errorf("manifest must include SKILL.md at the skill root")
	}
	root := "skills/" + m.Name + "/SKILL.md"
	var existing string
	if err := s.Pool.QueryRow(ctx, `SELECT path FROM agent_workspace WHERE agent_id=$1 AND path=$2 LIMIT 1`, agentID, root).Scan(&existing); err == nil {
		return "", 0, fmt.Errorf("skill %q already installed — `cumora skills delete %s` first if you want to reinstall", m.Name, m.Name)
	}
	company, err := s.AgentCompany(ctx, agentID)
	if err != nil {
		return "", 0, err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return "", 0, err
	}
	defer tx.Rollback(ctx)
	for _, f := range m.Files {
		if _, err := tx.Exec(ctx, `INSERT INTO agent_workspace (agent_id,path,body,company_id,updated_at) VALUES ($1,$2,$3,$4,NOW())`, agentID, "skills/"+m.Name+"/"+f.Path, f.Body, company); err != nil {
			return "", 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", 0, err
	}
	return m.Name, len(m.Files), nil
}
