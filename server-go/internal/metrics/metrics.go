// Package metrics holds the process-local Prometheus counter registry
// (metrics.ts parity). Counters are per-process; a multi-replica
// deployment aggregates via the scraper, not the app.
package metrics

import (
	"fmt"
	"sort"
	"strings"
	"sync"
)

var (
	mu       sync.Mutex
	counters = map[string]uint64{}
)

// Inc bumps one named counter with optional labels (metrics.inc parity).
func Inc(name string, labels map[string]string) {
	key := name
	if len(labels) > 0 {
		keys := make([]string, 0, len(labels))
		for k := range labels {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, k+"="+labels[k])
		}
		key = fmt.Sprintf("%s{%s}", name, strings.Join(parts, ","))
	}
	mu.Lock()
	counters[key]++
	mu.Unlock()
}

// Render emits the Prometheus text exposition.
func Render() string {
	mu.Lock()
	defer mu.Unlock()
	var b strings.Builder
	keys := make([]string, 0, len(counters))
	for k := range counters {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		name := k
		if i := strings.IndexByte(k, '{'); i >= 0 {
			name = k[:i]
		}
		fmt.Fprintf(&b, "# TYPE %s counter\n%s %d\n", name, k, counters[k])
	}
	return b.String()
}

// ResetForTests clears all counters.
func ResetForTests() {
	mu.Lock()
	counters = map[string]uint64{}
	mu.Unlock()
}
