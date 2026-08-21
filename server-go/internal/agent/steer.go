// Steering (steer.ts parity): mid-turn injection of new user messages
// into a running agent turn. A per-agent queue with debounce batching
// (1.5s), FIFO eviction, message-id dedup, body caps, and per-turn
// batch/byte budgets; an active tool batch older than the interrupt
// floor is aborted so the steer drains at the next hop boundary.
package agent

import (
	"sync"
	"time"
)

// Steer constants (steer.ts).
const (
	SteerDebounceMS       = 1500
	SteerSummarizeThreshold = 3
	SteerMaxBatchesPerTurn = 8
	SteerMaxBytesPerTurn   = 64 * 1024
	SteerMaxBodyBytes      = 4096
	SteerMaxQueueItems     = 100
	SteerInterruptAfterMS  = 20_000
)

// SteerItem is one queued steer message.
type SteerItem struct {
	MessageID      string
	Body           string
	ArrivedAt      time.Time
	// AuthorName + ConversationID tag each item so a multi-conversation
	// batch stays reply-routable (turn.ts renderSteerBatchVerbatim).
	AuthorName     string
	ConversationID string
}

// SteerQueue is one agent's steer state.
type SteerQueue struct {
	mu sync.Mutex

	queue       []SteerItem
	queuedIDs   map[string]bool
	batchReadyAt time.Time

	batchesDrainedThisTurn int
	bytesDrainedThisTurn   int
}

// NewSteerQueue builds an empty queue.
func NewSteerQueue() *SteerQueue {
	return &SteerQueue{queuedIDs: map[string]bool{}}
}

// Push enqueues a steer (dedup by message id, body capped at 4096 with
// a truncation marker, FIFO eviction at 100). Returns true when the
// item was accepted (false = duplicate).
func (q *SteerQueue) Push(item SteerItem) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if item.MessageID == "" {
		return false
	}
	if q.queuedIDs[item.MessageID] {
		return false
	}
	body := item.Body
	if len(body) > SteerMaxBodyBytes {
		body = body[:SteerMaxBodyBytes] + "... [truncated]"
	}
	safe := item
	safe.Body = body
	if len(q.queue) >= SteerMaxQueueItems {
		evicted := q.queue[0]
		q.queue = q.queue[1:]
		delete(q.queuedIDs, evicted.MessageID)
	}
	if len(q.queue) == 0 {
		q.batchReadyAt = item.ArrivedAt.Add(SteerDebounceMS * time.Millisecond)
	}
	q.queue = append(q.queue, safe)
	q.queuedIDs[safe.MessageID] = true
	return true
}

// CanDrain reports whether a batch is ready: queue non-empty, debounce
// elapsed, and per-turn budgets not exhausted.
func (q *SteerQueue) CanDrain(now time.Time) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.queue) == 0 {
		return false
	}
	if q.batchesDrainedThisTurn >= SteerMaxBatchesPerTurn {
		return false
	}
	if q.bytesDrainedThisTurn >= SteerMaxBytesPerTurn {
		return false
	}
	return !now.Before(q.batchReadyAt)
}

// Drain splices the whole queue as one batch and returns the items.
func (q *SteerQueue) Drain() []SteerItem {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.queue) == 0 {
		return nil
	}
	out := q.queue
	q.queue = nil
	q.queuedIDs = map[string]bool{}
	q.batchesDrainedThisTurn++
	for _, it := range out {
		q.bytesDrainedThisTurn += len(it.Body)
	}
	return out
}

// ResetTurn clears the per-turn budgets at turn start/end.
func (q *SteerQueue) ResetTurn() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.batchesDrainedThisTurn = 0
	q.bytesDrainedThisTurn = 0
}

// ToolBatch is the active tool-execution context that steer may abort.
type ToolBatch struct {
	StartedAt time.Time
	// Abort is called once when the interrupt floor is crossed (the
	// bash-tool equivalent kills the child; the hop loop then drains
	// the steer at the next boundary).
	Abort func()
}

// SteerHub owns per-agent queues + the active tool batch registry.
type SteerHub struct {
	mu     sync.Mutex
	queues map[string]*SteerQueue
	batches map[string]*ToolBatch
}

// NewSteerHub builds the hub.
func NewSteerHub() *SteerHub {
	return &SteerHub{queues: map[string]*SteerQueue{}, batches: map[string]*ToolBatch{}}
}

// Queue returns (creating) the agent's steer queue.
func (h *SteerHub) Queue(agentID string) *SteerQueue {
	h.mu.Lock()
	defer h.mu.Unlock()
	q, ok := h.queues[agentID]
	if !ok {
		q = NewSteerQueue()
		h.queues[agentID] = q
	}
	return q
}

// Push routes a steer into the agent's queue and interrupts the active
// tool batch when it has run past the floor (idempotent per batch).
func (h *SteerHub) Push(agentID string, item SteerItem) bool {
	accepted := h.Queue(agentID).Push(item)
	if !accepted {
		return false
	}
	h.mu.Lock()
	batch := h.batches[agentID]
	h.mu.Unlock()
	if batch != nil && time.Since(batch.StartedAt) >= SteerInterruptAfterMS*time.Millisecond {
		// Mark-and-abort once: the batch registry clears on completion,
		// so a second abort would target a NEW batch — guard by clearing
		// the registry entry before firing.
		h.mu.Lock()
		if h.batches[agentID] == batch {
			delete(h.batches, agentID)
		} else {
			batch = nil
		}
		h.mu.Unlock()
		if batch != nil && batch.Abort != nil {
			batch.Abort()
		}
	}
	return true
}

// RegisterActiveToolBatch records the in-flight batch (turn start of a
// tool hop).
func (h *SteerHub) RegisterActiveToolBatch(agentID string, batch *ToolBatch) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.batches[agentID] = batch
}

// ClearActiveToolBatch removes it (batch finished / aborted).
func (h *SteerHub) ClearActiveToolBatch(agentID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.batches, agentID)
}

// ActiveBatch returns the current batch (nil when none) — for tests.
func (h *SteerHub) ActiveBatch(agentID string) *ToolBatch {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.batches[agentID]
}
