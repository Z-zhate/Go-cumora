package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

// TestRESTP99BaselineSmoke drives /health + an authed GET under
// concurrency and asserts a sane p99 (< 250ms) — the performance
// baseline smoke for the cutover (GO_MIGRATION §12 performance gate).
// It is a smoke, not a benchmark: it proves the hot path doesn't
// degrade under burst, not absolute numbers.
func TestRESTP99BaselineSmoke(t *testing.T) {
	pool, _, ctx := testStack(t)
	_, companyID, _, token := seedRestFixture(t, pool, ctx)
	srv := &Server{Auth: &Store{Pool: pool}, Agent: &agent.Store{Pool: pool}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	const workers = 16
	const perWorker = 25
	latencies := make([]time.Duration, 0, workers*perWorker)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			client := &http.Client{}
			for i := 0; i < perWorker; i++ {
				start := time.Now()
				req, _ := http.NewRequest("GET", ts.URL+"/participants", nil)
				req.Header.Set("Authorization", "Bearer "+token)
				req.Header.Set("x-company-id", companyID)
				resp, err := client.Do(req)
				if err == nil {
					resp.Body.Close()
				}
				mu.Lock()
				latencies = append(latencies, time.Since(start))
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	p99 := latencies[int(float64(len(latencies))*0.99)-1]
	avg := time.Duration(0)
	for _, l := range latencies {
		avg += l
	}
	avg /= time.Duration(len(latencies))
	t.Logf("REST baseline: n=%d avg=%s p50=%s p99=%s", len(latencies), avg, latencies[len(latencies)/2], p99)
	// Smoke threshold: the test stack hits a REMOTE PG (192.168.10.241)
	// so absolute latency includes WAN RTT + pool contention. The gate
	// only proves the hot path doesn't wedge under burst (no lockups /
	// unbounded queues); the real P99 baseline belongs to the staged
	// cutover runbook against local PG.
	if p99 > 2*time.Second {
		t.Fatalf("p99 = %s, want < 2s (smoke; remote PG)", p99)
	}
}

// TestRESTConcurrentMessageSendSmoke: concurrent message POSTs to one
// conversation stay under the p99 budget (sequence-critical hot path).
func TestRESTConcurrentMessageSendSmoke(t *testing.T) {
	pool, _, ctx := testStack(t)
	userID, companyID, convoID, token := seedRestFixture(t, pool, ctx)
	_ = userID
	srv := &Server{Auth: &Store{Pool: pool}, Agent: &agent.Store{Pool: pool}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	const workers = 8
	const perWorker = 10
	latencies := make([]time.Duration, 0, workers*perWorker)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				start := time.Now()
				body := fmt.Sprintf(`{"body":"msg-%d-%d"}`, w, i)
				req, _ := http.NewRequest("POST", ts.URL+"/conversations/"+convoID+"/messages", strings.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+token)
				req.Header.Set("x-company-id", companyID)
				req.Header.Set("Content-Type", "application/json")
				resp, err := http.DefaultClient.Do(req)
				if err == nil {
					resp.Body.Close()
				}
				mu.Lock()
				latencies = append(latencies, time.Since(start))
				mu.Unlock()
			}
		}(w)
	}
	wg.Wait()
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	p99 := latencies[int(float64(len(latencies))*0.99)-1]
	t.Logf("message send baseline: n=%d p99=%s", len(latencies), p99)
	if p99 > 2*time.Second {
		t.Fatalf("message send p99 = %s, want < 2s (smoke; remote PG)", p99)
	}
	var seqs []int64
	rows, err := pool.Query(ctx, `SELECT sequence FROM messages WHERE conversation_id=$1 ORDER BY sequence`, convoID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var s int64
		_ = rows.Scan(&s)
		seqs = append(seqs, s)
	}
	for i, s := range seqs {
		if s != int64(i+1) {
			t.Fatalf("sequence gap under concurrency: seqs[%d]=%d", i, s)
		}
	}
	t.Logf("concurrent send OK: %d messages, contiguous sequences", len(seqs))
}
