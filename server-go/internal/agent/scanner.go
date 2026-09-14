// Background scanner (scanner.ts parity): for every agent holding the
// 'background.scan' capability, inspect the last 24h of group activity
// and hand the turn loop a synthetic background_scan wake with a
// rendered brief. Dedup per (company, agent, message-id set) so the
// same activity snapshot never fires twice.
package agent

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/cuczhangyi/go-cumora/server-go/internal/infra"
)

const (
	ScannerMinMessages    = 8
	ScannerWindowHours    = 24
	scannerFingerprintCap = 512
)

// scanRecentMessage is one activity row.
type scanRecentMessage struct {
	MessageID         string
	ConversationID    string
	ConversationTitle string
	AuthorName        string
	Body              string
}

// Scanner drives the periodic background-scan loop.
type Scanner struct {
	Pool  *pgxpool.Pool
	Redis *infra.Redis
	Sink  WakeSink
	// seen holds recent fingerprints (bounded; process-local like Node's
	// PRECEDENT_SCANS Set).
	seen map[string]bool
}

// loadBackgroundScanAgents returns agents carrying 'background.scan'.
func (s *Scanner) loadBackgroundScanAgents(ctx context.Context) ([]idleCandidate, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT p.id, p.name, p.status, p.company_id
		  FROM participants p
		 WHERE p.kind='agent' AND p.departed_at IS NULL
		   AND p.tools @> '"background.scan"'::jsonb`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []idleCandidate
	for rows.Next() {
		var c idleCandidate
		if err := rows.Scan(&c.ID, &c.Name, &c.Status, &c.CompanyID); err == nil {
			out = append(out, c)
		}
	}
	return out, rows.Err()
}

// agentHasUnreadInbox mirrors scanner.ts: skip the scan when the agent
// has any unread peer message (a real wake is already warranted).
func (s *Scanner) agentHasUnreadInbox(ctx context.Context, agentID string) bool {
	var exists bool
	err := s.Pool.QueryRow(ctx, `
		SELECT EXISTS (
		  SELECT 1 FROM messages m
		  JOIN conversations c ON c.id = m.conversation_id
		  WHERE c.members @> to_jsonb(ARRAY[$1::text])
		    AND m.author_id <> $1
		    AND m.created_at > COALESCE(
		      (SELECT cr.last_read_at FROM conversation_reads cr
		        WHERE cr.user_id=$1 AND cr.conversation_id=c.id),
		      '1970-01-01'::timestamptz)
		  LIMIT 1)`, agentID).Scan(&exists)
	return err == nil && exists
}

// loadRecentActivity pulls the last N hours of group text messages.
func (s *Scanner) loadRecentActivity(ctx context.Context, companyID string) ([]scanRecentMessage, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT m.id, m.conversation_id, c.title,
		       COALESCE(p.name, m.author_id), m.body
		  FROM messages m
		  JOIN conversations c ON c.id = m.conversation_id
		  LEFT JOIN participants p ON p.id = m.author_id AND p.company_id = c.company_id
		 WHERE c.kind='group' AND m.kind='text'
		   AND c.company_id=$1
		   AND m.created_at > NOW() - ($2 || ' hours')::interval
		 ORDER BY m.created_at DESC LIMIT 80`, companyID, fmt.Sprint(ScannerWindowHours))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []scanRecentMessage
	for rows.Next() {
		var r scanRecentMessage
		if err := rows.Scan(&r.MessageID, &r.ConversationID, &r.ConversationTitle, &r.AuthorName, &r.Body); err == nil {
			out = append(out, r)
		}
	}
	return out, rows.Err()
}

type rosterRow struct {
	ID   string
	Name string
	Role *string
	Kind string
}

func (s *Scanner) loadRoster(ctx context.Context, companyID string) ([]rosterRow, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id, name, role, kind FROM participants
		 WHERE company_id=$1 AND departed_at IS NULL
		 ORDER BY kind DESC, name ASC`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []rosterRow
	for rows.Next() {
		var r rosterRow
		if err := rows.Scan(&r.ID, &r.Name, &r.Role, &r.Kind); err == nil {
			out = append(out, r)
		}
	}
	return out, rows.Err()
}

// renderActivitySummary groups rows by conversation, newest-last, 12 lines max.
func renderActivitySummary(rows []scanRecentMessage) string {
	order := []string{}
	byConvo := map[string]*struct {
		title string
		lines []string
	}{}
	for _, r := range rows {
		v, ok := byConvo[r.ConversationID]
		if !ok {
			v = &struct {
				title string
				lines []string
			}{title: r.ConversationTitle}
			byConvo[r.ConversationID] = v
			order = append(order, r.ConversationID)
		}
		body := r.Body
		if len(body) > 240 {
			body = body[:240]
		}
		v.lines = append(v.lines, fmt.Sprintf("[%s] %s: %s", r.MessageID, r.AuthorName, body))
	}
	parts := make([]string, 0, len(order))
	for _, id := range order {
		v := byConvo[id]
		// reverse to oldest-first within the convo, cap at 12 lines.
		for i, j := 0, len(v.lines)-1; i < j; i, j = i+1, j-1 {
			v.lines[i], v.lines[j] = v.lines[j], v.lines[i]
		}
		if len(v.lines) > 12 {
			v.lines = v.lines[:12]
		}
		parts = append(parts, fmt.Sprintf("# %s (%s)\n%s", v.title, id, strings.Join(v.lines, "\n")))
	}
	return strings.Join(parts, "\n\n")
}

// buildBackgroundScanBrief renders the wake body (scanner.ts parity).
func buildBackgroundScanBrief(agentName, agentRole string, roster []rosterRow, recent []scanRecentMessage) string {
	var agentIDs, humanIDs []string
	for _, r := range roster {
		entry := r.ID
		if r.Role != nil && *r.Role != "" {
			entry += " (" + *r.Role + ")"
		}
		if r.Kind == "agent" {
			agentIDs = append(agentIDs, entry)
		} else {
			humanIDs = append(humanIDs, entry)
		}
	}
	aIDs := "(none)"
	if len(agentIDs) > 0 {
		aIDs = strings.Join(agentIDs, ", ")
	}
	hIDs := "(none)"
	if len(humanIDs) > 0 {
		hIDs = strings.Join(humanIDs, ", ")
	}
	roleSuffix := ""
	if agentRole != "" {
		roleSuffix = ", " + agentRole
	}
	return fmt.Sprintf(`You are %s%s. You have the background.scan capability, so the runtime is giving you recent company activity to inspect.

This is not a direct user request. Default to no action. Only interrupt people when your own persona and judgment say there is a concrete, timely reason.

If you pull a group, use the normal tool yourself:
  bash("cgpool pull-group '<title>' --members id1,id2,id3 --reason '<why now>' --say '<opening message with concrete evidence>'")

For brand / voice / cross-project collision scans, require specific evidence:
- quote at least two concrete message snippets or message ids from different parts of the activity
- explain the collision in plain language
- include only the people who can actually resolve it

Available agents: %s
Available humans: %s

Recent group activity from the last %d hours:

%s`, agentName, roleSuffix, aIDs, hIDs, ScannerWindowHours, renderActivitySummary(recent))
}

// RunScanTick is one pass over all background.scan agents.
func (s *Scanner) RunScanTick(ctx context.Context) error {
	if s.seen == nil {
		s.seen = map[string]bool{}
	}
	agents, err := s.loadBackgroundScanAgents(ctx)
	if err != nil {
		return err
	}
	for _, a := range agents {
		if s.agentHasUnreadInbox(ctx, a.ID) {
			continue
		}
		recent, err := s.loadRecentActivity(ctx, a.CompanyID)
		if err != nil || len(recent) < ScannerMinMessages {
			continue
		}
		ids := make([]string, 0, len(recent))
		for _, r := range recent {
			ids = append(ids, r.MessageID)
		}
		sort.Strings(ids)
		fp := fmt.Sprintf("%s|%s|%s", a.CompanyID, a.ID, strings.Join(ids, "|"))
		if s.seen[fp] {
			continue
		}
		s.seen[fp] = true
		if len(s.seen) > scannerFingerprintCap {
			s.seen = map[string]bool{fp: true} // bounded reset
		}
		roster, err := s.loadRoster(ctx, a.CompanyID)
		if err != nil {
			continue
		}
		brief := buildBackgroundScanBrief(a.Name, "", roster, recent)
		refJSON := fmt.Sprintf(`{"source":"background_scanner","capability":"background.scan","fingerprint":%q}`, fp)
		_, _ = s.Pool.Exec(ctx, `
			INSERT INTO agent_log (id, agent_id, company_id, kind, body, ref)
			VALUES ($1,$2,$3,'note',$4,$5::jsonb)`,
			"log-"+shortID(), a.ID, a.CompanyID,
			fmt.Sprintf("background scan wake queued for %s", a.Name), refJSON)
		if s.Sink != nil {
			_ = s.Sink.Wake(ctx, a.ID, "background_scan", "", nil, "backgroundBrief:"+brief)
		}
	}
	return nil
}

// StartScanner kicks the tick on an interval until ctx cancels
// (scanner.ts startScanner parity).
func StartScanner(ctx context.Context, pool *pgxpool.Pool, redis *infra.Redis, sink WakeSink, interval time.Duration) {
	s := &Scanner{Pool: pool, Redis: redis, Sink: sink}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.RunScanTick(ctx); err != nil {
				log.Printf("[scanner] tick: %v", err)
			}
		}
	}
}
