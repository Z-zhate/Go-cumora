// Mention parsing (router.ts parseMentionTargets parity): `@<id>` or
// `@<display name>` tokens in card title/description and comment bodies
// are parsed at write-time; the deduped id list is stored on the row and
// echoed onto the broadcast event. Both human and agent ids resolve
// identically. Boundary rules are exact so prose like "email@host" or
// "@all" behaves the same as Node.
package api

import (
	"context"
	"regexp"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// MentionTarget is one resolvable participant.
type MentionTarget struct {
	ID   string
	Name string
}

var mentionFallbackRe = regexp.MustCompile(`^@([a-zA-Z0-9][a-zA-Z0-9_-]{0,63})`)

func isWordOrAt(c byte) bool {
	return c == '@' || c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func isMentionTail(c byte) bool {
	return c == '_' || c == '-' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// ParseMentionTargets extracts deduped participant ids from prose.
func ParseMentionTargets(text string, targets []MentionTarget) []string {
	if text == "" {
		return []string{}
	}
	type candidate struct {
		id    string
		token string
	}
	var candidates []candidate
	for _, p := range targets {
		if p.ID != "" {
			candidates = append(candidates, candidate{id: p.ID, token: p.ID})
		}
		if name := strings.TrimSpace(p.Name); name != "" {
			candidates = append(candidates, candidate{id: p.ID, token: name})
		}
	}
	// Longest token first (Node sorts by token length desc).
	sort.SliceStable(candidates, func(a, b int) bool {
		return len(candidates[a].token) > len(candidates[b].token)
	})

	lower := strings.ToLower(text)
	seen := map[string]bool{}
	out := []string{}

	for i := 0; i < len(text); i++ {
		if text[i] != '@' {
			continue
		}
		// Start boundary: previous char must not be word-ish or '@'.
		if i > 0 && isWordOrAt(text[i-1]) {
			continue
		}
		rest := lower[i+1:]
		var matched *candidate
		for idx := range candidates {
			c := &candidates[idx]
			if strings.HasPrefix(rest, strings.ToLower(c.token)) {
				end := i + 1 + len(c.token)
				if end >= len(text) || !isMentionTail(text[end]) {
					matched = c
					break
				}
			}
		}
		var id string
		advance := 0
		if matched != nil {
			id = matched.id
			advance = len(matched.token)
		} else {
			if m := mentionFallbackRe.FindStringSubmatch(text[i:]); m != nil {
				id = strings.ToLower(m[1])
				advance = len(m[0]) - 1 // skip past '@token'
			}
		}
		if id == "" || id == "all" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
		i += advance
	}
	return out
}

// LoadMentionTargets returns active participants for a company.
func LoadMentionTargets(ctx context.Context, pool *pgxpool.Pool, companyID string) ([]MentionTarget, error) {
	rows, err := pool.Query(ctx, `
		SELECT id, name FROM participants
		 WHERE company_id = $1 AND departed_at IS NULL`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MentionTarget
	for rows.Next() {
		var t MentionTarget
		if err := rows.Scan(&t.ID, &t.Name); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ParseMentions loads targets and extracts ids in one step.
func ParseMentions(ctx context.Context, pool *pgxpool.Pool, companyID, text string) ([]string, error) {
	targets, err := LoadMentionTargets(ctx, pool, companyID)
	if err != nil {
		return nil, err
	}
	return ParseMentionTargets(text, targets), nil
}
