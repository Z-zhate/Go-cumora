package computer

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestAdaptivePacerBackoffAndRecovery(t *testing.T) {
	p := NewAdaptivePacer(10*time.Millisecond, 80*time.Millisecond)
	if p.Interval() != 10*time.Millisecond {
		t.Fatalf("base interval: %s", p.Interval())
	}
	p.OnRateLimited()
	p.OnRateLimited()
	if p.Interval() != 40*time.Millisecond {
		t.Fatalf("backoff interval: %s", p.Interval())
	}
	for range adaptiveOKBeforeHalve {
		p.OnOK()
	}
	if p.Interval() != 20*time.Millisecond {
		t.Fatalf("first recovery interval: %s", p.Interval())
	}
}

func TestWakeCoordinatorDebouncesAndCoalescesBusyRerun(t *testing.T) {
	var mu sync.Mutex
	var batches [][]Wake
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	c := NewWakeCoordinator(CoordinatorConfig{
		Debounce:         15 * time.Millisecond,
		BigBrainParallel: 1,
		TriageParallel:   1,
		MinSpawnInterval: 0,
		MaxSpawnInterval: 0,
		EngineCooldown:   50 * time.Millisecond,
	}, func(_ context.Context, _ string, wakes []Wake) error {
		mu.Lock()
		batches = append(batches, wakes)
		mu.Unlock()
		started <- struct{}{}
		if len(batches) == 1 {
			<-release
		}
		return nil
	})
	defer c.Close()
	_ = c.Submit(context.Background(), Wake{AgentID: "a", ConversationID: "c1"})
	_ = c.Submit(context.Background(), Wake{AgentID: "a", ConversationID: "c2"})
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("debounced turn did not start")
	}
	_ = c.Submit(context.Background(), Wake{AgentID: "a", ConversationID: "c3"})
	close(release)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("coalesced rerun did not start")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(batches) != 2 || len(batches[0]) != 2 || len(batches[1]) < 1 {
		t.Fatalf("batches: %#v", batches)
	}
}

func TestWakeCoordinatorCooldownSuppressesWake(t *testing.T) {
	var mu sync.Mutex
	turns := 0
	c := NewWakeCoordinator(CoordinatorConfig{Debounce: 5 * time.Millisecond, EngineCooldown: time.Hour}, func(context.Context, string, []Wake) error {
		mu.Lock()
		turns++
		mu.Unlock()
		return nil
	})
	defer c.Close()
	c.RateLimited("a")
	_ = c.Submit(context.Background(), Wake{AgentID: "a"})
	time.Sleep(30 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if turns != 0 {
		t.Fatalf("cooldown wake ran: %d", turns)
	}
}
