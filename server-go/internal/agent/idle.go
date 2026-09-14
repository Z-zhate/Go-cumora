// Idle / heartbeat scheduler (idle.ts parity): once per tick, pick one
// quiet agent per tenant and hand the turn loop a synthetic idle wake.
// Agenda-aware: before waking, ask the (injectable) classifier whether
// this agent has actionable Kanban cards or current-slot Calendar
// events. Actionable → focused brief wake; empty agenda → generic
// heartbeat; healthy "skip" verdict → cost-saving silence; classifier
// ERROR → fall back to the generic wake so an outage doesn't silently
// no-op every assigned agent.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/cuczhangyi/go-cumora/server-go/internal/infra"
)

// IdleMinQuietMinDefault mirrors env.IDLE_MIN_QUIET_MIN (25 minutes).
const IdleMinQuietMinDefault = 25

// idleCandidate is one pickAgent row.
type idleCandidate struct {
	ID        string
	Name      string
	Status    string
	CompanyID string
	LastSpoke *time.Time
}

// PickIdleAgent selects up to 5 random avail/resting agents in the
// company, then returns the first whose last message is older than the
// quiet cutoff (or who never spoke).
func PickIdleAgent(ctx context.Context, pool *pgxpool.Pool, companyID string, minQuietMin int) (*idleCandidate, error) {
	if minQuietMin <= 0 {
		minQuietMin = IdleMinQuietMinDefault
	}
	rows, err := pool.Query(ctx, `
		WITH picked AS (
			SELECT p.id, p.name, p.status, p.company_id
			  FROM participants p
			 WHERE p.kind = 'agent'
			   AND p.departed_at IS NULL
			   AND p.company_id = $1
			   AND p.status IN ('avail', 'resting')
			 ORDER BY random()
			 LIMIT 5
		)
		SELECT picked.id, picked.name, picked.status, picked.company_id,
		       (SELECT MAX(m.created_at) FROM messages m WHERE m.author_id = picked.id)
		  FROM picked`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cutoff := time.Now().Add(-time.Duration(minQuietMin) * time.Minute)
	for rows.Next() {
		var c idleCandidate
		if err := rows.Scan(&c.ID, &c.Name, &c.Status, &c.CompanyID, &c.LastSpoke); err != nil {
			return nil, err
		}
		if c.LastSpoke == nil || c.LastSpoke.Before(cutoff) {
			return &c, nil
		}
	}
	return nil, rows.Err()
}

// recordIdleWake drops the agent_log breadcrumb with the tick's verdict
// (idle.ts recordIdleWake parity).
func recordIdleWake(ctx context.Context, pool *pgxpool.Pool, a *idleCandidate, verdict string, cards, events int, focus string) {
	ref := map[string]any{
		"source": "idle_scheduler", "companyId": a.CompanyID,
		"status": a.Status, "agendaCards": cards, "agendaEvents": events,
		"agendaVerdict": verdict,
	}
	if focus != "" {
		ref["agendaFocus"] = focus
	}
	refJSON, _ := json.Marshal(ref)
	_, _ = pool.Exec(ctx, `
		INSERT INTO agent_log (id, agent_id, company_id, kind, body, ref)
		VALUES ($1,$2,$3,'note',$4,$5::jsonb)`,
		"log-"+shortID(), a.ID, a.CompanyID,
		fmt.Sprintf("idle wake queued for %s", a.Name), string(refJSON))
}

// RenderAgendaBrief builds the focused brief body for an actionable
// agenda wake (agenda.ts renderAgendaBrief parity).
func RenderAgendaBrief(a AgentAgenda, focus string) string {
	var b strings.Builder
	b.WriteString("This wake comes from your own agenda — Kanban cards assigned to you and Calendar slots that are due now. The system has already triaged that there is real work to progress here, so act: pick the most timely item, move it forward (write the card comment, ship the deliverable, send the DM, draft the doc), and call set_turn_status when done. Override the generic \"default to doing nothing\" stance for this wake.\n\n")
	if focus != "" {
		fmt.Fprintf(&b, "Focus from agenda triage: %s\n\n", focus)
	}
	if len(a.Cards) > 0 {
		fmt.Fprintf(&b, "Your active Kanban cards (%d):\n", len(a.Cards))
		for _, c := range a.Cards {
			tag := "@you mentioned"
			if c.Assigned {
				tag = "assigned to you"
			}
			fmt.Fprintf(&b, "- %s  [%s / %s]  %s  (%s)\n", c.ID, c.BoardTitle, c.ColumnTitle, c.Title, tag)
			if c.Description != nil && *c.Description != "" {
				d := *c.Description
				if len(d) > 200 {
					d = d[:200]
				}
				fmt.Fprintf(&b, "    %s\n", d)
			}
		}
		b.WriteString("\nInspect with: bash(\"cgpool kanban show <board_id>\") or bash(\"cgpool card show <card_id>\").\n")
	}
	if len(a.Events) > 0 {
		fmt.Fprintf(&b, "\nCalendar events in your current slot (%d):\n", len(a.Events))
		for _, e := range a.Events {
			fmt.Fprintf(&b, "- %s  at %s  %s\n", e.ID, e.StartAt.Format(time.RFC3339), e.Title)
			if e.AgentPrompt != nil && *e.AgentPrompt != "" {
				p := *e.AgentPrompt
				if len(p) > 240 {
					p = p[:240]
				}
				fmt.Fprintf(&b, "    prompt: %s\n", p)
			}
		}
	}
	return b.String()
}

// IdleClassifier is the injectable agenda gate (idle.ts ClassifyFn).
// Returns (actionable, focus, failed). failed=true means the classifier
// itself errored — the caller falls back to the generic idle wake.
type IdleClassifier func(ctx context.Context, agenda AgentAgenda) (actionable bool, focus string, failed bool)

// IdleScheduler drives the per-tenant heartbeat loop.
type IdleScheduler struct {
	Pool       *pgxpool.Pool
	Redis      *infra.Redis
	Sink       WakeSink
	Classifier IdleClassifier
	// MinQuietMin is IDLE_MIN_QUIET_MIN (0 → default 25).
	MinQuietMin int
}

// RunIdleTick scans every tenant and fires at most one idle wake each.
func (s *IdleScheduler) RunIdleTick(ctx context.Context) error {
	rows, err := s.Pool.Query(ctx, `SELECT id FROM companies`)
	if err != nil {
		return err
	}
	var tenants []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			tenants = append(tenants, id)
		}
	}
	rows.Close()

	for _, companyID := range tenants {
		agentRow, err := PickIdleAgent(ctx, s.Pool, companyID, s.MinQuietMin)
		if err != nil || agentRow == nil {
			continue
		}
		store := &Store{Pool: s.Pool}
		agenda, err := store.LoadAgenda(ctx, agentRow.ID, companyID, time.Now())
		if err != nil {
			continue
		}
		hasItems := len(agenda.Cards) > 0 || len(agenda.Events) > 0

		wake := func(reason string) {
			recordIdleWake(ctx, s.Pool, agentRow, reason, len(agenda.Cards), len(agenda.Events), "")
			if s.Sink != nil {
				_ = s.Sink.Wake(ctx, agentRow.ID, "idle", "", nil, "")
			}
		}

		if !hasItems {
			// Empty agenda → generic heartbeat (original behavior).
			recordIdleWake(ctx, s.Pool, agentRow, "empty", 0, 0, "")
			if s.Sink != nil {
				_ = s.Sink.Wake(ctx, agentRow.ID, "idle", "", nil, "")
			}
			continue
		}

		actionable, focus, failed := false, "", false
		if s.Classifier != nil {
			actionable, focus, failed = s.Classifier(ctx, agenda)
		} else {
			// No classifier wired → fail-open to actionable so the brief
			// path is exercised (matches Node's fail-open-on-error only;
			// without any classifier we prefer waking over silence).
			actionable = true
		}

		switch {
		case !failed && !actionable:
			// Healthy skip — cerebellum spent, brain stays resting.
			recordIdleWake(ctx, s.Pool, agentRow, "skip", len(agenda.Cards), len(agenda.Events), focus)
		case failed:
			// Classifier outage must NOT silence the agent.
			log.Printf("[idle] classifier error for %s — falling back to generic wake", agentRow.ID)
			wake("classifier_error")
		default:
			// Actionable → focused brief wake.
			brief := RenderAgendaBrief(agenda, focus)
			recordIdleWake(ctx, s.Pool, agentRow, "actionable", len(agenda.Cards), len(agenda.Events), focus)
			if s.Sink != nil {
				note := fmt.Sprintf("backgroundBrief:%s", brief)
				_ = s.Sink.Wake(ctx, agentRow.ID, "background_scan", "", nil, note)
			}
		}
	}
	return nil
}

// StartIdleScheduler runs the tick on an interval until ctx cancels
// (idle.ts startIdleScheduler parity; default 60s like Node's index.ts).
func StartIdleScheduler(ctx context.Context, pool *pgxpool.Pool, redis *infra.Redis, sink WakeSink, interval time.Duration) {
	s := &IdleScheduler{Pool: pool, Redis: redis, Sink: sink}
	if interval <= 0 {
		interval = time.Minute
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.RunIdleTick(ctx); err != nil {
				log.Printf("[idle] tick: %v", err)
			}
		}
	}
}
