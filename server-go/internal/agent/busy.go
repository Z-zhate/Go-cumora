// Busy heartbeat (turn.ts parity): while an agent is mid-turn it holds
// a cgpool:busy:<agent> lease (TTL 5s, renewed every 2s). The scheduler
// reads it to route a new message either as a fresh wake (idle agent)
// or a steer injection (busy agent). A hard crash auto-clears via TTL;
// turn end clears it explicitly so the gap between turn-end and lease
// expiry can't mis-route a wake as a steer.
package agent

import (
	"context"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/infra"
)

const (
	// BusyLeaseTTL mirrors turn.ts's 5s lease.
	BusyLeaseTTL = 5 * time.Second
	// BusyHeartbeatInterval mirrors turn.ts's 2s renewal.
	BusyHeartbeatInterval = 2 * time.Second
)

func busyKey(agentID string) string {
	return "cgpool:busy:" + agentID
}

// RecordBusyHeartbeat writes/renews the busy lease (SET EX ttl).
func RecordBusyHeartbeat(ctx context.Context, r *infra.Redis, agentID string, ttl time.Duration) {
	if ttl <= 0 {
		ttl = BusyLeaseTTL
	}
	_ = r.Set(ctx, busyKey(agentID), "1", ttl)
}

// ClearBusyHeartbeat removes the lease (turn-end explicit clear).
func ClearBusyHeartbeat(ctx context.Context, r *infra.Redis, agentID string) {
	_ = r.Del(ctx, busyKey(agentID))
}

// IsBusy reports whether the agent holds a busy lease (scheduler's
// wake-vs-steer routing probe).
func IsBusy(ctx context.Context, r *infra.Redis, agentID string) bool {
	v, err := r.Get(ctx, busyKey(agentID))
	return err == nil && v != ""
}

// StartBusyHeartbeat writes the lease immediately, then renews on the
// interval until ctx is cancelled (turn-start → turn-end window).
func StartBusyHeartbeat(ctx context.Context, r *infra.Redis, agentID string) {
	RecordBusyHeartbeat(ctx, r, agentID, BusyLeaseTTL) // close the gap before the first tick
	ticker := time.NewTicker(BusyHeartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			RecordBusyHeartbeat(ctx, r, agentID, BusyLeaseTTL)
		}
	}
}
