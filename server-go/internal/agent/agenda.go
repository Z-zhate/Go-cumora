// Agenda — proactive wake scans (agenda.ts parity: cards assigned or
// @-mentioning the agent + calendar events in the imminence window +
// stalled conversations). The classifier hook decides which entries
// warrant a wake; nil hook = fail-open (all entries pass).
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)
type StalledConvo struct {
	ConversationID   string
	Kind             string
	Title            *string
	LastMessageID    string
	LastAuthorID     string
	LastAuthorName   string
	LastAuthorIsSelf bool
	LastBody         string
	MinutesSilent    int
	RecentTail       *string
}

// AgendaCard is a kanban card the agent owns or was @-mentioned on.
type AgendaCard struct {
	ID          string
	BoardID     string
	BoardTitle  string
	ColumnID    string
	ColumnTitle string
	Title       string
	Description *string
	AssigneeID  *string
	Mentions    []string
	UpdatedAt   time.Time
	Assigned    bool // true when assignee_id == agentID, false when only @mentioned
}

// AgendaEvent is a calendar event due in the current imminence window.
type AgendaEvent struct {
	ID                    string
	Title                 string
	Description           *string
	StartAt               time.Time
	AgentPrompt           *string
	TargetConversationID  *string
}

// AgentAgenda bundles the three agenda sources. Mirrors Node agenda.ts.
type AgentAgenda struct {
	Cards  []AgendaCard
	Events []AgendaEvent
	Stalls []StalledConvo
}

// Decide is the injectable agenda classifier (the Node equivalent
// decides which entries warrant a nudge). Implementations return the
// subset that should fire a wake (and may tag the reason).
type Decide func(ctx context.Context, agenda AgentAgenda) ActionableAgenda

// ActionableAgenda is the classifier's verdict — only these entries
// fire wakes; the rest are dropped before the wake stream.
type ActionableAgenda struct {
	Cards     []AgendaCard
	Events    []AgendaEvent
	Stalls    []StalledConvo
	Reason    string // human-readable summary surfaced on the ledger row
}

// Lookbehind / lookahead windows for "due in this slot" calendar events
// (Node agenda.ts: CALENDAR_LOOKBEHIND_MS = 10min, CALENDAR_LOOKAHEAD_MS = 5min).
const (
	CalendarLookbehindMS = 10 * 60 * 1000
	CalendarLookaheadMS  = 5 * 60 * 1000
	// Cards "untouched for 30 days" filter (Node agenda.ts loadAgendaCards).
	AgendaCardStaleDays = 30
)

// MaxAgendaCards / Events cap (mirrors Node LIMIT 10).
const (
	maxAgendaCards  = 10
	maxAgendaEvents = 10
	maxAgendaStalls = 10
)

// StallMinMS / StallMaxMS are the silence window for stalled convo
// detection (cli.ts / agenda.ts).
const (
	StallMinMS = 5 * 60 * 1000
	StallMaxMS = 6 * 60 * 60 * 1000
)

func (s *Store) LoadStalledConversations(ctx context.Context, agentID, companyID string, minMs, maxMs int64) ([]StalledConvo, error) {
	if minMs <= 0 {
		minMs = StallMinMS
	}
	if maxMs <= 0 {
		maxMs = StallMaxMS
	}
	minSec := minMs / 1000
	maxSec := maxMs / 1000
	conn, err := s.Pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SET enable_seqscan = off"); err != nil {
		return nil, err
	}
	defer conn.Exec(ctx, "RESET enable_seqscan")
	rows, err := conn.Query(ctx, `
		WITH convos AS (
			SELECT c.id, c.kind, c.title
			FROM conversations c
			WHERE c.company_id = $2 AND c.members @> to_jsonb(ARRAY[$1::text])
		)
		SELECT co.id, co.kind, co.title,
		       m.id, m.author_id,
		       COALESCE(p.name, m.author_id),
		       (m.author_id = $1),
		       LEFT(m.body, 160),
		       (EXTRACT(EPOCH FROM (NOW() - m.created_at)) / 60)::int AS minutes_silent,
		       (
		           SELECT string_agg(t.line, E'\n' ORDER BY t.created_at ASC)
		             FROM (
		               SELECT COALESCE(tp.name, tm.author_id) || ': ' || LEFT(tm.body, 100) AS line, tm.created_at
		                 FROM messages tm
		                 LEFT JOIN participants tp ON tp.id = tm.author_id AND tp.company_id = $2
		                WHERE tm.conversation_id = co.id AND tm.kind = 'text'
		                ORDER BY tm.sequence DESC LIMIT 3
		             ) t
		       ) AS recent_tail
		FROM convos co
		JOIN LATERAL (
			SELECT tm.id, tm.author_id, tm.body, tm.created_at
			FROM messages tm
			WHERE tm.conversation_id = co.id AND tm.kind = 'text'
			ORDER BY tm.sequence DESC LIMIT 1
		) m ON true
		LEFT JOIN participants p ON p.id = m.author_id AND p.company_id = $2
		WHERE EXTRACT(EPOCH FROM (NOW() - m.created_at)) BETWEEN $3 AND $4
		ORDER BY m.created_at DESC
		LIMIT $5`,
		agentID, companyID, minSec, maxSec, maxAgendaStalls)
	if err != nil {
		return nil, err
	}
	var out []StalledConvo
	for rows.Next() {
		var sc StalledConvo
		if err := rows.Scan(&sc.ConversationID, &sc.Kind, &sc.Title,
			&sc.LastMessageID, &sc.LastAuthorID, &sc.LastAuthorName, &sc.LastAuthorIsSelf,
			&sc.LastBody, &sc.MinutesSilent, &sc.RecentTail); err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, rows.Err()
}

// LoadAgendaCards returns kanban cards assigned to or @-mentioning the
// agent in non-Done columns, touched within the last 30 days.
func (s *Store) LoadAgendaCards(ctx context.Context, agentID, companyID string) ([]AgendaCard, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT c.id, c.board_id, b.title, c.column_id, col.title,
		       c.title, c.description, c.assignee_id,
		       COALESCE(c.mentions, '[]'::jsonb), c.updated_at
		FROM board_cards c
		JOIN boards b ON b.id = c.board_id
		JOIN board_columns col ON col.id = c.column_id
		WHERE b.company_id = $2
		  AND col.title <> 'Done'
		  AND (c.assignee_id = $1 OR c.mentions @> to_jsonb($1::text))
		  AND c.updated_at > NOW() - INTERVAL '30 days'
		ORDER BY c.updated_at DESC
		LIMIT $3`,
		agentID, companyID, maxAgendaCards)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AgendaCard
	for rows.Next() {
		var c AgendaCard
		var mentionsJSON []byte
		if err := rows.Scan(&c.ID, &c.BoardID, &c.BoardTitle, &c.ColumnID, &c.ColumnTitle,
			&c.Title, &c.Description, &c.AssigneeID, &mentionsJSON, &c.UpdatedAt); err != nil {
			return nil, err
		}
		c.Assigned = c.AssigneeID != nil && *c.AssigneeID == agentID
		_ = decodeStringArray(mentionsJSON, &c.Mentions)
		out = append(out, c)
	}
	return out, rows.Err()
}

// LoadAgendaEvents returns calendar events assigned to the agent whose
// start_at falls inside the imminence window (lookbehind / lookahead).
func (s *Store) LoadAgendaEvents(ctx context.Context, agentID, companyID string, now time.Time) ([]AgendaEvent, error) {
	floor := now.Add(-time.Duration(CalendarLookbehindMS) * time.Millisecond)
	ceiling := now.Add(time.Duration(CalendarLookaheadMS) * time.Millisecond)
	rows, err := s.Pool.Query(ctx, `
		SELECT id, title, description, start_at, agent_prompt, target_conversation_id
		FROM calendar_events
		WHERE company_id = $1
		  AND assignee_id = $2
		  AND status = 'active'
		  AND start_at BETWEEN $3 AND $4
		ORDER BY start_at ASC
		LIMIT $5`,
		companyID, agentID, floor, ceiling, maxAgendaEvents)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AgendaEvent
	for rows.Next() {
		var e AgendaEvent
		if err := rows.Scan(&e.ID, &e.Title, &e.Description, &e.StartAt, &e.AgentPrompt, &e.TargetConversationID); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// LoadAgenda bundles all three sources into one AgentAgenda.
func (s *Store) LoadAgenda(ctx context.Context, agentID, companyID string, now time.Time) (AgentAgenda, error) {
	cards, err := s.LoadAgendaCards(ctx, agentID, companyID)
	if err != nil {
		return AgentAgenda{}, fmt.Errorf("agenda cards: %w", err)
	}
	events, err := s.LoadAgendaEvents(ctx, agentID, companyID, now)
	if err != nil {
		return AgentAgenda{}, fmt.Errorf("agenda events: %w", err)
	}
	stalls, err := s.LoadStalledConversations(ctx, agentID, companyID, StallMinMS, StallMaxMS)
	if err != nil {
		// Agenda scans must fail-open (the agent's heartbeat must not
		// crash on a transient PG hiccup; Node swallows the error too).
		stalls = nil
	}
	return AgentAgenda{Cards: cards, Events: events, Stalls: stalls}, nil
}

// ScanAgenda is the legacy single-source scan kept for back-compat;
// it now returns the same shape as Node agenda.ts ScanAgenda (the
// stalled subset is wrapped in AgentAgenda).
func ScanAgenda(ctx context.Context, s *Store, agentID, companyID string, decide Decide) ([]StalledConvo, error) {
	agenda, err := s.LoadAgenda(ctx, agentID, companyID, time.Now())
	if err != nil {
		return nil, err
	}
	if decide == nil {
		return agenda.Stalls, nil
	}
	return decide(ctx, agenda).Stalls, nil
}

// ClassifyAndFilter runs the (possibly nil) decide hook against the
// agenda and returns the actionable subset. nil decide = fail-open
// (everything passes through, reason "fail-open").
func ClassifyAndFilter(ctx context.Context, agenda AgentAgenda, decide Decide) ActionableAgenda {
	if decide == nil {
		return ActionableAgenda{
			Cards:  agenda.Cards,
			Events: agenda.Events,
			Stalls: agenda.Stalls,
			Reason: "fail-open",
		}
	}
	return decide(ctx, agenda)
}

// InStallWindow reports whether a last-message age falls in the stall
// window (pure, for tests).
func InStallWindow(age time.Duration) bool {
	return age >= StallMinMS*time.Millisecond && age <= StallMaxMS*time.Millisecond
}

// decodeStringArray decodes a JSON array of strings in place.
func decodeStringArray(raw []byte, dst *[]string) error {
	if len(raw) == 0 {
		*dst = nil
		return nil
	}
	var v []string
	if err := json.Unmarshal(raw, &v); err != nil {
		*dst = nil
		return err
	}
	*dst = v
	return nil
}

// block for the wake classifier prompt.
func renderAgendaForClassifier(a AgentAgenda) string {
	var b strings.Builder
	if len(a.Cards) > 0 {
		for _, c := range a.Cards {
			tag := "mentioned"
			if c.Assigned {
				tag = "assigned"
			}
			fmt.Fprintf(&b, "  - [%s] %q in %s / %s (id=%s, updated %s)\n",
				tag, c.Title, c.BoardTitle, c.ColumnTitle, c.ID, c.UpdatedAt.Format(time.RFC3339))
		}
	}
	if len(a.Events) > 0 {
		fmt.Fprintf(&b, "Calendar events in current slot (%d):\n", len(a.Events))
		for _, e := range a.Events {
			fmt.Fprintf(&b, "  - %s @ %s (id=%s)\n", e.Title, e.StartAt.Format(time.RFC3339), e.ID)
		}
	}
	if len(a.Stalls) > 0 {
		fmt.Fprintf(&b, "Stalled conversations (%d):\n", len(a.Stalls))
		for _, s := range a.Stalls {
			t := ""
			if s.Title != nil {
				t = *s.Title
			}
			fmt.Fprintf(&b, "  - %s (%s) silent %dmin\n", s.ConversationID, t, s.MinutesSilent)
		}
	}
	return b.String()
}