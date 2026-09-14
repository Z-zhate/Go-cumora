// cgpool status — tenant-scoped agent status roster (cli.ts cmdStatus
// parity). Scoped to the caller's own company (the cross-tenant leak
// was fixed in the Node version — kept here).
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// AgentStatus is one roster row.
type AgentStatus struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Kind   string `json:"kind"`
}

// AgentCompany resolves the caller's company id (agentCompany parity).
func (s *Store) AgentCompany(ctx context.Context, agentID string) (string, error) {
	var companyID string
	err := s.Pool.QueryRow(ctx,
		`SELECT company_id FROM participants WHERE id = $1 AND kind = 'agent'`,
		agentID).Scan(&companyID)
	if err != nil {
		return "", err
	}
	return companyID, nil
}

// AgentStatuses lists the company's agents, name-ascending.
func (s *Store) AgentStatuses(ctx context.Context, companyID string) ([]AgentStatus, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id, name, status, kind FROM participants
		 WHERE company_id = $1 AND kind = 'agent' AND departed_at IS NULL
		 ORDER BY name ASC`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AgentStatus
	for rows.Next() {
		var r AgentStatus
		if err := rows.Scan(&r.ID, &r.Name, &r.Status, &r.Kind); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// BuildTeamRosterText mirrors personas.ts rosterSection: all humans
// first, then agents excluding self; every id is a valid DM/pull-group
// target. The runtime endpoint exposes this prompt-ready string rather
// than the internal status rows.
func (s *Store) BuildTeamRosterText(ctx context.Context, companyID, selfID string) (string, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id, name, COALESCE(role,''), kind FROM participants
		 WHERE company_id=$1 AND departed_at IS NULL
		 ORDER BY kind DESC, name ASC`, companyID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	type member struct{ ID, Name, Role, Kind string }
	var humans, agents []member
	for rows.Next() {
		var m member
		if err := rows.Scan(&m.ID, &m.Name, &m.Role, &m.Kind); err != nil {
			return "", err
		}
		if m.Kind == "agent" {
			if m.ID != selfID {
				agents = append(agents, m)
			}
		} else if m.Kind == "human" {
			humans = append(humans, m)
		}
	}
	if len(humans) == 0 && len(agents) == 0 {
		return "", nil
	}
	var b strings.Builder
	b.WriteString("YOUR TEAMMATES — every id below is a valid target for `cgpool dm <id> …` and `cgpool pull-group … --members <id,…>` (people and agents are equally first-class members):\n")
	if len(humans) > 0 {
		b.WriteString("People (human teammates — answer them first):\n")
		for _, m := range humans {
			fmt.Fprintf(&b, "- %s — %s", m.ID, m.Name)
			if m.Role != "" {
				fmt.Fprintf(&b, ", %s", m.Role)
			}
			b.WriteByte('\n')
		}
	}
	if len(agents) > 0 {
		b.WriteString("Agents:\n")
		for _, m := range agents {
			role := m.Role
			if role == "" {
				role = "agent"
			}
			fmt.Fprintf(&b, "- %s — %s, %s\n", m.ID, m.Name, role)
		}
	}
	return strings.TrimSuffix(b.String(), "\n"), rows.Err()
}

// Status renders the roster for the caller (text or JSON).
func Status(ctx context.Context, s *Store, me string, asJSON bool) (string, error) {
	companyID, err := s.AgentCompany(ctx, me)
	if err != nil {
		return "", fmt.Errorf("cannot resolve company for %s", me)
	}
	rows, err := s.AgentStatuses(ctx, companyID)
	if err != nil {
		return "", err
	}
	if asJSON {
		out, err := json.MarshalIndent(rows, "", "  ")
		if err != nil {
			return "", err
		}
		return string(out), nil
	}
	var b strings.Builder
	b.WriteString("agent              status\n-----------------------------\n")
	for _, r := range rows {
		name := r.Name
		if len(name) < 8 {
			name += strings.Repeat(" ", 8-len(name))
		}
		id := r.ID
		if len(id) < 6 {
			id += strings.Repeat(" ", 6-len(id))
		}
		fmt.Fprintf(&b, "%s (%s)  %s\n", name, id, r.Status)
	}
	return b.String(), nil
}
