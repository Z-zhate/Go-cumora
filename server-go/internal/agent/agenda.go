// Agenda — proactive wake scans (agenda.ts parity, the scanning half;
// the classifier/decide hook is injectable and the wake sink lands with
// the turn loop). Stalled conversations = the agent's memberships whose
// latest text message sits in the [STALL_MIN_MS, STALL_MAX_MS] silence
// window.
package agent

import (
	"context"
	"time"
)

// StalledConvo is one candidate for a stall wake.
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

const (
	// StallMinMS / StallMaxMS mirror agenda.ts defaults.
	StallMinMS = 5 * 60 * 1000
	StallMaxMS = 6 * 60 * 60 * 1000
)

// LoadStalledConversations returns the agent's stalled memberships
// (latest text message within the silence window), newest-first, capped
// at 10. Uses the members GIN via enable_seqscan=off on a dedicated
// connection (same approach as LoadAgentInbox).
func (s *Store) LoadStalledConversations(ctx context.Context, agentID, companyID string, minMs, maxMs int64) ([]StalledConvo, error) {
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
		SELECT co.id AS conversation_id, co.kind, co.title,
		       m.id AS last_message_id, m.author_id AS last_author_id,
		       COALESCE(p.name, m.author_id) AS last_author_name,
		       (m.author_id = $1) AS last_author_is_self,
		       LEFT(m.body, 160) AS last_body,
		       (EXTRACT(EPOCH FROM (NOW() - m.created_at)) / 60)::int AS minutes_silent,
		       (
		         SELECT string_agg(t.line, E'\n' ORDER BY t.created_at ASC)
		           FROM (
		             SELECT COALESCE(tp.name, tm.author_id) || ': ' || LEFT(tm.body, 100) AS line, tm.created_at
		               FROM messages tm
		               LEFT JOIN participants tp ON tp.id = tm.author_id AND tp.company_id = $2
		              WHERE tm.conversation_id = co.id AND tm.kind = 'text'
		              ORDER BY tm.created_at DESC
		              LIMIT 6
		           ) t
		       ) AS recent_tail
		  FROM convos co
		  JOIN LATERAL (
		    SELECT * FROM messages mm
		     WHERE mm.conversation_id = co.id AND mm.kind = 'text'
		     ORDER BY mm.created_at DESC
		     LIMIT 1
		  ) m ON true
		  LEFT JOIN participants p ON p.id = m.author_id AND p.company_id = $2
		 WHERE m.created_at <= NOW() - ($3::double precision * INTERVAL '1 millisecond')
		   AND m.created_at >= NOW() - ($4::double precision * INTERVAL '1 millisecond')
		 ORDER BY m.created_at DESC
		 LIMIT 10`,
		agentID, companyID, minMs, maxMs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StalledConvo
	for rows.Next() {
		var c StalledConvo
		var minutes string
		if err := rows.Scan(&c.ConversationID, &c.Kind, &c.Title,
			&c.LastMessageID, &c.LastAuthorID, &c.LastAuthorName, &c.LastAuthorIsSelf,
			&c.LastBody, &minutes, &c.RecentTail); err != nil {
			return nil, err
		}
		for _, ch := range minutes {
			if ch < '0' || ch > '9' {
				break
			}
			c.MinutesSilent = c.MinutesSilent*10 + int(ch-'0')
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Decide is the injectable agenda gate (the Node classifier: does this
// stall warrant a nudge?). Implementations may consult the recent tail.
type Decide func(ctx context.Context, c StalledConvo) (actionable bool)

// ScanAgenda returns the stalled candidates, filtered by the decide
// hook (nil decide = all candidates pass, wake fail-open).
func ScanAgenda(ctx context.Context, s *Store, agentID, companyID string, decide Decide) ([]StalledConvo, error) {
	stalled, err := s.LoadStalledConversations(ctx, agentID, companyID, StallMinMS, StallMaxMS)
	if err != nil {
		return nil, err
	}
	if decide == nil {
		return stalled, nil
	}
	out := stalled[:0]
	for _, c := range stalled {
		if decide(ctx, c) {
			out = append(out, c)
		}
	}
	return out, nil
}

// InStallWindow reports whether a last-message age falls in the stall
// window (pure, for tests).
func InStallWindow(age time.Duration) bool {
	return age >= StallMinMS*time.Millisecond && age <= StallMaxMS*time.Millisecond
}
