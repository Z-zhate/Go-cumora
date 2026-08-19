// cumora status — tenant-scoped agent status roster (cli.ts cmdStatus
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
