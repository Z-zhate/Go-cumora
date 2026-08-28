// Participants REST surface (router.ts GET /participants parity):
// roster for the sidebar + recipient picker. Two behaviors matter:
//  1. stale busy-status lease sweep (thinking/working/waiting past the
//     lease window demote back to avail) — same BUSY_STATUS_LEASE_MS
//     constant the turn runner heartbeats with;
//  2. email resolution: agents carry their minted address on
//     participants.email; humans get their auth email ONLY when they are
//     actually a member of this company (the cm JOIN is the leak guard).
//
// Agents with a NULL email (lazy mint not yet triggered) get their
// deterministic address computed on read so the recipient picker never
// hides a fresh agent.
package api

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// BUSY_STATUS_LEASE_MS is the turn busy-heartbeat window; statuses older
// than this are presumed crashed and demoted. Mirrors turn.ts.
const BUSY_STATUS_LEASE_MS = 15000

// ParticipantRow is one roster entry.
type ParticipantRow struct {
	ID              string     `json:"id"`
	Kind            string     `json:"kind"`
	Name            string     `json:"name"`
	Role            *string    `json:"role"`
	Initial         string     `json:"initial"`
	AvatarBg        string     `json:"avatarBg"`
	AvatarURL       *string    `json:"avatarUrl"`
	Status          string     `json:"status"`
	StatusUpdatedAt *time.Time `json:"statusUpdatedAt"`
	Bio             *string    `json:"bio"`
	Tools           []string   `json:"tools"`
	SystemPrompt    *string    `json:"systemPrompt"`
	Model           *string    `json:"model"`
	Email           *string    `json:"email"`
	CompanySlug     *string    `json:"-"`
	DepartedAt      *time.Time `json:"departedAt"`
	ComputerID      *string    `json:"computerId"`
	Engine          *string    `json:"engine"`
	FastModel       *string    `json:"fastModel"`
}

// ParticipantStore is the DB surface.
type ParticipantStore struct {
	Pool *pgxpool.Pool
}

// List sweeps stale busy statuses then returns the roster.
func (s *ParticipantStore) List(ctx context.Context, tenant string, emailDomain string) ([]ParticipantRow, error) {
	// Lease sweep: any agent stuck in a busy state past the heartbeat
	// window is presumed dead — demote to avail so the UI isn't lying.
	if _, err := s.Pool.Exec(ctx, `
		UPDATE participants
		   SET status = 'avail', status_updated_at = NOW()
		 WHERE company_id = $1
		   AND kind = 'agent'
		   AND departed_at IS NULL
		   AND status IN ('thinking', 'working', 'waiting')
		   AND status_updated_at < NOW() - ($2::int * INTERVAL '1 millisecond')`,
		tenant, BUSY_STATUS_LEASE_MS); err != nil {
		return nil, err
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT p.id, p.kind, p.name, p.role, p.initial,
		       p.avatar_bg, p.avatar_url,
		       p.status, p.status_updated_at,
		       p.bio, p.tools, p.system_prompt, p.model,
		       p.computer_id, p.engine, p.fast_model,
		       COALESCE(
		         p.email,
		         CASE WHEN p.kind = 'human' AND cm.user_id IS NOT NULL THEN u.email END
		       ) AS email,
		       comp.slug AS company_slug,
		       p.departed_at
		  FROM participants p
		  JOIN companies comp ON comp.id = p.company_id
		  LEFT JOIN company_members cm
		         ON cm.user_id = p.id AND cm.company_id = p.company_id
		  LEFT JOIN users u ON u.id = cm.user_id
		 WHERE p.company_id = $1
		 ORDER BY p.kind DESC, p.name ASC`, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ParticipantRow, 0)
	for rows.Next() {
		var r ParticipantRow
		var tools []string
		if err := rows.Scan(&r.ID, &r.Kind, &r.Name, &r.Role, &r.Initial, &r.AvatarBg,
			&r.AvatarURL, &r.Status, &r.StatusUpdatedAt, &r.Bio, &tools, &r.SystemPrompt,
			&r.Model, &r.ComputerID, &r.Engine, &r.FastModel, &r.Email, &r.CompanySlug,
			&r.DepartedAt); err != nil {
			return nil, err
		}
		r.Tools = tools
		// Deterministic address for agents whose lazy mint hasn't fired yet.
		if r.Email == nil && r.Kind == "agent" && r.CompanySlug != nil && emailDomain != "" {
			addr := ComputeAgentAddress(r.ID, *r.CompanySlug, emailDomain)
			if addr != "" {
				r.Email = &addr
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ComputeAgentAddress mirrors email.ts computeAgentAddress:
// `<sanitized id>.<sanitized slug>@<domain>`. Returns "" when parts
// sanitize away.
func ComputeAgentAddress(agentID, companySlug, domain string) string {
	local := safeLocalPart(agentID)
	slug := safeSlugPart(companySlug)
	if local == "" || slug == "" {
		return ""
	}
	return local + "." + slug + "@" + domain
}

// safeLocalPart lowercases, maps non-alnum to '-', and collapses runs.
func safeLocalPart(id string) string {
	return sanitizePart(id)
}

// safeSlugPart same policy for the slug half.
func safeSlugPart(slug string) string {
	return sanitizePart(slug)
}

func sanitizePart(s string) string {
	var b strings.Builder
	prevDash := false
	for _, c := range strings.ToLower(s) {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
			b.WriteRune(c)
			prevDash = false
		} else if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}
