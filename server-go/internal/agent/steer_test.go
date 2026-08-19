package agent

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestSteerQueueDebounceAndDrain(t *testing.T) {
	q := NewSteerQueue()
	now := time.Now()

	// Not ready before debounce elapses.
	q.Push(SteerItem{MessageID: "m1", Body: "hi", ArrivedAt: now})
	if q.CanDrain(now) {
		t.Fatal("must not drain before the debounce window")
	}
	if !q.CanDrain(now.Add((SteerDebounceMS + 100) * time.Millisecond)) {
		t.Fatal("must drain after the debounce window")
	}
	// Drain takes the whole batch.
	items := q.Drain()
	if len(items) != 1 || items[0].MessageID != "m1" {
		t.Fatalf("drain: %+v", items)
	}
	if q.CanDrain(now.Add(time.Second)) {
		t.Fatal("empty queue must not drain")
	}
}

func TestSteerQueueDedupAndCap(t *testing.T) {
	q := NewSteerQueue()
	now := time.Now()
	// Duplicate message id dropped.
	if !q.Push(SteerItem{MessageID: "m1", Body: "a", ArrivedAt: now}) {
		t.Fatal("first push accepted")
	}
	if q.Push(SteerItem{MessageID: "m1", Body: "b", ArrivedAt: now}) {
		t.Fatal("duplicate must be dropped")
	}
	// Body cap.
	long := string(make([]byte, SteerMaxBodyBytes+100))
	q.Push(SteerItem{MessageID: "m2", Body: long, ArrivedAt: now})
	items := q.Drain()
	for _, it := range items {
		if it.MessageID == "m2" && len(it.Body) != SteerMaxBodyBytes+len("... [truncated]") {
			t.Fatalf("body not capped: %d", len(it.Body))
		}
	}
	// FIFO eviction at 100.
	q2 := NewSteerQueue()
	for i := 0; i < SteerMaxQueueItems+5; i++ {
		q2.Push(SteerItem{MessageID: "m" + itoa(int64(i)), Body: "x", ArrivedAt: now})
	}
	items = q2.Drain()
	if len(items) != SteerMaxQueueItems {
		t.Fatalf("queue size = %d, want %d", len(items), SteerMaxQueueItems)
	}
	if items[0].MessageID != "m5" {
		t.Fatalf("oldest not evicted: first = %s", items[0].MessageID)
	}
}

func TestSteerBudgetsAndReset(t *testing.T) {
	q := NewSteerQueue()
	now := time.Now()
	// Batches budget: 8 drains then blocked.
	for i := 0; i < SteerMaxBatchesPerTurn; i++ {
		q.Push(SteerItem{MessageID: "m" + itoa(int64(i)), Body: "x", ArrivedAt: now})
		q.Drain()
	}
	q.Push(SteerItem{MessageID: "m-extra", Body: "x", ArrivedAt: now.Add(time.Second)})
	// batchReadyAt = arrivedAt + debounce = now+2.5s; check inside that
	// window with the budget exhausted → blocked.
	if q.CanDrain(now.Add(2 * time.Second)) {
		t.Fatal("batch budget exhausted")
	}
	q.ResetTurn()
	// Budget restored + debounce elapsed → drain allowed.
	if !q.CanDrain(now.Add(3 * time.Second)) {
		t.Fatal("reset must restore the budget")
	}
}

func TestSteerInterrupt(t *testing.T) {
	h := NewSteerHub()
	agentID := "agent-steer"
	var aborted atomic.Bool
	old := &ToolBatch{StartedAt: time.Now().Add(-30 * time.Second), Abort: func() { aborted.Store(true) }}
	h.RegisterActiveToolBatch(agentID, old)

	// A steer during a long-running batch aborts it.
	h.Push(agentID, SteerItem{MessageID: "m1", Body: "interrupt!", ArrivedAt: time.Now()})
	if !aborted.Load() {
		t.Fatal("long-running batch must be aborted")
	}
	// Registry cleared after abort: a second steer doesn't re-abort.
	h.Push(agentID, SteerItem{MessageID: "m2", Body: "again", ArrivedAt: time.Now()})
	if h.ActiveBatch(agentID) != nil {
		t.Fatal("batch should be cleared after abort")
	}
	// A fresh short batch is NOT interrupted.
	var shortAborted atomic.Bool
	short := &ToolBatch{StartedAt: time.Now(), Abort: func() { shortAborted.Store(true) }}
	h.RegisterActiveToolBatch(agentID, short)
	h.Push(agentID, SteerItem{MessageID: "m3", Body: "quick", ArrivedAt: time.Now()})
	if shortAborted.Load() {
		t.Fatal("short batch must not be aborted")
	}
}
