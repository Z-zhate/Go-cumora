package computer

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type fakeKubectl struct {
	mu        sync.Mutex
	calls     int
	active    int
	maxActive int
	delay     time.Duration
	err       error
}

func (f *fakeKubectl) Apply(ctx context.Context, _ []byte) error {
	f.mu.Lock()
	f.calls++
	f.active++
	if f.active > f.maxActive {
		f.maxActive = f.active
	}
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.active--
		f.mu.Unlock()
	}()
	select {
	case <-time.After(f.delay):
		return f.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestOrchestratorDeduplicatesInFlightApply(t *testing.T) {
	fake := &fakeKubectl{delay: 20 * time.Millisecond}
	o := NewOrchestrator(fake, 2, time.Second)
	defer o.Close()
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- o.EnsurePod(context.Background(), "agent-a", []byte("manifest"))
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.calls != 1 {
		t.Fatalf("expected one apply, got %d", fake.calls)
	}
}

func TestOrchestratorBoundsDifferentKeysAndTimeouts(t *testing.T) {
	fake := &fakeKubectl{delay: 30 * time.Millisecond}
	o := NewOrchestrator(fake, 1, 10*time.Millisecond)
	defer o.Close()
	var wg sync.WaitGroup
	for _, key := range []string{"a", "b"} {
		wg.Add(1)
		go func(key string) {
			defer wg.Done()
			if err := o.EnsurePod(context.Background(), key, nil); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("%s error = %v", key, err)
			}
		}(key)
	}
	wg.Wait()
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.maxActive > 1 {
		t.Fatalf("concurrency exceeded: %d", fake.maxActive)
	}
}

func TestFuseAdmission(t *testing.T) {
	a := FuseAdmission{Threshold: 0.90}
	if !a.Allow(700, 1000, 100) {
		t.Fatal("70% + 10% should be admitted")
	}
	if a.Allow(800, 1000, 100) {
		t.Fatal("90% should be rejected")
	}
	if a.Allow(0, 0, 0) {
		t.Fatal("unknown limit must fail closed")
	}
}
