// Kubernetes maintenance loops (orchestrator.ts/index.ts parity).
// Pod GC is wired into cmd/server when ENABLE_AGENT_POD_GC is not false;
// a kubectl outage is fail-open and only logs, preserving pending work.
package computer

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type podLister interface {
	ListPods(context.Context) ([]byte, error)
}

// ParsePodInfos converts kubectl get pods -o json into the pure GC
// input used by RunPodGC.
func ParsePodInfos(raw []byte) ([]PodInfo, error) {
	var doc struct {
		Items []struct {
			Metadata struct {
				Name              string    `json:"name"`
				CreationTimestamp time.Time `json:"creationTimestamp"`
			} `json:"metadata"`
			Status struct {
				Phase string `json:"phase"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	out := make([]PodInfo, 0, len(doc.Items))
	for _, p := range doc.Items {
		if p.Metadata.Name != "" {
			out = append(out, PodInfo{Name: p.Metadata.Name, Phase: p.Status.Phase, CreatedAt: p.Metadata.CreationTimestamp})
		}
	}
	return out, nil
}

// RunPodGCTick lists and deletes terminal/stale agent pods.
func RunPodGCTick(ctx context.Context, l podLister, runner KubectlRunner, now time.Time) (PodGCResult, error) {
	raw, err := l.ListPods(ctx)
	if err != nil {
		return PodGCResult{}, err
	}
	pods, err := ParsePodInfos(raw)
	if err != nil {
		return PodGCResult{}, err
	}
	return RunPodGC(ctx, runner, pods, PodGCOptions{Now: func() time.Time { return now }}), nil
}

// StartPodGCLoop runs the first pass immediately and then every interval.
func StartPodGCLoop(ctx context.Context, runner *ExecKubectlRunner, interval time.Duration) {
	if interval <= 0 {
		interval = time.Minute
	}
	tick := func() {
		res, err := RunPodGCTick(ctx, runner, runner, time.Now())
		if err != nil {
			log.Printf("[pod-gc] tick failed: %v", err)
			return
		}
		if res.Deleted > 0 {
			log.Printf("[pod-gc] deleted=%d scanned=%d", res.Deleted, res.Scanned)
		}
	}
	tick()
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			tick()
		}
	}
}

type pvcLister interface {
	ListPVCs(context.Context) ([]byte, error)
}

// ParsePVCInfos parses the PVC list and recovers the agent id from the
// canonical annotation, with a safe name fallback for pre-annotation PVCs.
func ParsePVCInfos(raw []byte) ([]PVCInfo, error) {
	var doc struct {
		Items []struct {
			Metadata struct {
				Name              string            `json:"name"`
				CreationTimestamp time.Time         `json:"creationTimestamp"`
				Annotations       map[string]string `json:"annotations"`
			} `json:"metadata"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	out := make([]PVCInfo, 0, len(doc.Items))
	for _, item := range doc.Items {
		if item.Metadata.Name == "" {
			continue
		}
		agentID := item.Metadata.Annotations["cumora.dev/agent-id"]
		if agentID == "" {
			agentID = strings.TrimSuffix(strings.TrimPrefix(item.Metadata.Name, "agent-"), "-chrome")
		}
		out = append(out, PVCInfo{Name: item.Metadata.Name, AgentID: agentID, CreatedAt: item.Metadata.CreationTimestamp})
	}
	return out, nil
}

type PVCRecency struct {
	DepartedAt *time.Time
	LastWakeAt *time.Time
}

func PlanPVCGC(pvcs []PVCInfo, agents map[string]PVCRecency, now time.Time, idleThreshold time.Duration) []PVCInfo {
	if idleThreshold <= 0 {
		idleThreshold = 30 * 24 * time.Hour
	}
	out := make([]PVCInfo, 0)
	for _, pvc := range pvcs {
		a, ok := agents[pvc.AgentID]
		if !ok || a.DepartedAt != nil || (a.LastWakeAt != nil && now.Sub(*a.LastWakeAt) > idleThreshold) {
			out = append(out, pvc)
		}
	}
	return out
}

type PVCGCResult struct{ Scanned, Deleted int }

func RunChromePVCGCTick(ctx context.Context, l pvcLister, runner KubectlRunner, recency map[string]PVCRecency, now time.Time, idleThreshold time.Duration) (PVCGCResult, error) {
	raw, err := l.ListPVCs(ctx)
	if err != nil {
		return PVCGCResult{}, err
	}
	pvcs, err := ParsePVCInfos(raw)
	if err != nil {
		return PVCGCResult{}, err
	}
	result := PVCGCResult{Scanned: len(pvcs)}
	for _, pvc := range PlanPVCGC(pvcs, recency, now, idleThreshold) {
		if runner.Delete(ctx, "pvc", pvc.Name) == nil {
			result.Deleted++
		}
	}
	return result, nil
}

// StartChromePVCGCLoop runs the Node-equivalent hourly profile-volume sweep.
func StartChromePVCGCLoop(ctx context.Context, pool *pgxpool.Pool, runner *ExecKubectlRunner, interval, idleThreshold time.Duration) {
	if interval <= 0 {
		interval = time.Hour
	}
	if idleThreshold <= 0 {
		idleThreshold = 30 * 24 * time.Hour
	}
	tick := func() {
		rows, err := pool.Query(ctx, `SELECT p.id, p.departed_at, MAX(ar.started_at) FROM participants p LEFT JOIN agent_runs ar ON ar.agent_id=p.id WHERE p.kind='agent' GROUP BY p.id, p.departed_at`)
		if err != nil {
			log.Printf("[chrome-pvc-gc] recency query failed: %v", err)
			return
		}
		recency := map[string]PVCRecency{}
		for rows.Next() {
			var id string
			var departed, last *time.Time
			if rows.Scan(&id, &departed, &last) == nil {
				recency[id] = PVCRecency{DepartedAt: departed, LastWakeAt: last}
			}
		}
		rows.Close()
		result, err := RunChromePVCGCTick(ctx, runner, runner, recency, time.Now(), idleThreshold)
		if err != nil {
			log.Printf("[chrome-pvc-gc] tick failed: %v", err)
			return
		}
		if result.Deleted > 0 {
			log.Printf("[chrome-pvc-gc] deleted=%d scanned=%d", result.Deleted, result.Scanned)
		}
	}
	tick()
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			tick()
		}
	}
}

type nodeLister interface {
	ListNodes(context.Context) ([]byte, error)
}

// StartClusterFuseMonitor mirrors Node's sustained cluster-pressure worker.
// It is intentionally fail-open on kubectl errors: admission and wake
// delivery must not be made unavailable by a telemetry outage.
func StartClusterFuseMonitor(ctx context.Context, runner interface {
	nodeLister
	podLister
}, interval time.Duration, alert func(string)) {
	if interval <= 0 {
		interval = time.Minute
	}
	thresholds := DefaultFusePressureThresholds()
	state := &FusePressureState{}
	tick := func() {
		nodes, err := runner.ListNodes(ctx)
		if err != nil {
			log.Printf("[fuse-monitor] nodes query failed: %v", err)
			return
		}
		pods, err := runner.ListPods(ctx)
		if err != nil {
			log.Printf("[fuse-monitor] pods query failed: %v", err)
			return
		}
		used, capacity := ParseClusterFuse(string(nodes), string(pods))
		pending := countPendingPods(pods)
		ratio := 0.0
		if capacity > 0 {
			ratio = float64(used) / float64(capacity)
		}
		if fire, reason := EvaluateFusePressureSample(state, pending, ratio, time.Now().UnixMilli(), thresholds); fire {
			if alert != nil {
				alert(reason)
			} else {
				log.Printf("[fuse-monitor] sustained pressure: %s", reason)
			}
		}
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			tick()
		}
	}
}

func countPendingPods(raw []byte) int {
	var doc struct {
		Items []struct {
			Status struct {
				Phase string `json:"phase"`
			} `json:"status"`
		} `json:"items"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return 0
	}
	n := 0
	for _, item := range doc.Items {
		if item.Status.Phase == "Pending" {
			n++
		}
	}
	return n
}
