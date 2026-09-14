// Package presence — human WS presence (ws.ts parity): per-user
// connection counts coalesce multiple tabs/devices; 0→1 flips the
// participant to 'avail', 1→0 to 'resting'. Boot demotes stale 'avail'
// humans from a previous run.
package presence

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/cuczhangyi/go-cumora/server-go/internal/infra"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Tracker is the per-process connection counter.
type Tracker struct {
	mu    sync.Mutex
	conns map[string]int
	store *Store
}

// NewTracker builds the tracker over the status store.
func NewTracker(store *Store) *Tracker {
	return &Tracker{conns: map[string]int{}, store: store}
}

// Connect registers a socket for the user. Returns true when this was
// the 0→1 transition (caller should flip to avail).
func (t *Tracker) Connect(userID string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	cur := t.conns[userID]
	t.conns[userID] = cur + 1
	return cur == 0
}

// Disconnect deregisters a socket. Returns true when this was the
// 1→0 transition (caller should flip to resting).
func (t *Tracker) Disconnect(userID string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	cur := t.conns[userID]
	if cur <= 1 {
		delete(t.conns, userID)
		return true
	}
	t.conns[userID] = cur - 1
	return false
}

// Count returns the user's open-connection count (tests).
func (t *Tracker) Count(userID string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.conns[userID]
}

// Store persists participant status transitions + publishes CH_STATUS.
type Store struct {
	Pool  *pgxpool.Pool
	Redis *infra.Redis
}

// SetStatus flips a participant's status (avail/resting/etc) and
// publishes CH_STATUS — parity with ws.ts setStatus.
func (s *Store) SetStatus(ctx context.Context, participantID, status string) error {
	var companyID string
	err := s.Pool.QueryRow(ctx, `
		UPDATE participants
		   SET status = $2, status_updated_at = NOW()
		 WHERE id = $1
		 RETURNING company_id`,
		participantID, status).Scan(&companyID)
	if err != nil {
		return err
	}
	if s.Redis != nil {
		payload, _ := json.Marshal(map[string]any{
			"type":          "participants.status",
			"participantId": participantID,
			"status":        status,
			"companyId":     companyID,
		})
		_ = s.Redis.Publish(ctx, "cgpool:status", string(payload))
	}
	return nil
}

// ResetOnBoot demotes every human still flagged 'avail' (stale from a
// previous run) to 'resting'. Returns the demoted count.
func (s *Store) ResetOnBoot(ctx context.Context) (int, error) {
	tag, err := s.Pool.Exec(ctx, `
		UPDATE participants
		   SET status = 'resting', status_updated_at = NOW()
		 WHERE kind = 'human' AND status = 'avail'`)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}
