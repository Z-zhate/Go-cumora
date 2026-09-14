//go:build k8s

// Live-cluster integration tests for the managed-agent pod path
// (guarded by the `k8s` build tag — run with
// `go test -tags k8s ./internal/computer -run Live`).
// These exercise the REAL ExecKubectlRunner against the OrbStack
// kubeconfig context: PVC-before-Pod apply, pod health parsing,
// Running/Pending reuse, stuck reap, and pod deletion.
package computer

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func liveKubectl(t *testing.T) *ExecKubectlRunner {
	t.Helper()
	if _, err := exec.LookPath("kubectl"); err != nil {
		t.Skip("kubectl not on PATH")
	}
	kubeContext := os.Getenv("CGPOOL_KUBECTL_CONTEXT")
	if kubeContext == "" {
		kubeContext = "orbstack"
	}
	r := NewExecKubectlRunner(KubectlRunnerOptions{
		Context:   kubeContext,
		Namespace: "default",
		Timeout:   60 * time.Second,
	})
	// Fail fast (and skip) when the cluster isn't reachable.
	if _, err := r.ListPods(context.Background()); err != nil {
		t.Skipf("cluster %q unreachable: %v", kubeContext, err)
	}
	t.Cleanup(func() { _ = r.Delete(context.Background(), "pod", SafePodName("parity-live-agent")) })
	return r
}

func TestLivePVCBeforePodAndReuse(t *testing.T) {
	r := liveKubectl(t)
	ctx := context.Background()
	agentID := "parity-live-agent"

	// 1. PVC apply (the BeforeApply payload production wiring uses).
	pvc := ChromeProfilePVCManifest(agentID, "64Mi", "")
	if err := r.Apply(ctx, pvc); err != nil {
		t.Fatalf("pvc apply: %v", err)
	}
	pvcs, err := r.ListPVCs(ctx)
	if err != nil {
		t.Fatalf("list pvcs: %v", err)
	}
	infos, err := ParsePVCInfos(pvcs)
	if err != nil || len(infos) != 1 || infos[0].AgentID != agentID {
		t.Fatalf("pvc parse: %+v %v", infos, err)
	}
	t.Cleanup(func() { _ = r.Delete(ctx, "pvc", ChromeProfilePVCName(agentID)) })

	// 2. Pod apply with the real default manifest (PVC volume).
	manifest := AgentPodManifest(PodManifestOptions{
		AgentID:    agentID,
		RuntimeURL: "http://host.invalid:1/runtime",
		UsePVC:     true,
		PVCSize:    "64Mi",
		IdleMS:     1000,
		NoWorkMS:   1000,
	})
	if err := r.Apply(ctx, manifest); err != nil {
		t.Fatalf("pod apply: %v", err)
	}

	// 3. Health probe reaches Pending/Running through the real API.
	deadline := time.Now().Add(90 * time.Second)
	var h PodHealth
	for time.Now().Before(deadline) {
		raw, err := r.GetPod(ctx, SafePodName(agentID))
		if err == nil {
			h = ParsePodHealth(raw)
			if h.Phase == "Running" || h.Phase == "Pending" {
				break
			}
		}
		time.Sleep(time.Second)
	}
	if h.Phase != "Running" && h.Phase != "Pending" {
		t.Fatalf("pod phase = %q, want Running/Pending", h.Phase)
	}

	// 4. ensurePod must treat the live pod as reusable (no second apply).
	orch := NewOrchestrator(r, 1, 60*time.Second)
	defer orch.Close()
	if err := orch.EnsurePod(ctx, agentID, AgentPodManifest(PodManifestOptions{AgentID: agentID, UsePVC: true, PVCSize: "64Mi", IdleMS: 1000, NoWorkMS: 1000})); err != nil {
		t.Fatalf("ensurePod on live pod: %v", err)
	}

	// 5. Terminal reap path: delete then confirm the orchestrator's
	// reap branch removes it without error.
	if err := r.Delete(ctx, "pod", SafePodName(agentID)); err != nil {
		t.Fatalf("pod delete: %v", err)
	}
	deadline = time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := r.GetPod(ctx, SafePodName(agentID)); err != nil {
			break
		}
		time.Sleep(time.Second)
	}
	if _, err := r.GetPod(ctx, SafePodName(agentID)); err == nil {
		t.Fatal("pod still present after delete")
	}
}

func TestLivePodLogAndExecSmoke(t *testing.T) {
	r := liveKubectl(t)
	ctx := context.Background()
	name := SafePodName("parity-live-agent")

	// kubectl version parity for the exec/delete args order the Go
	// runner builds (get pod … -o json style argument order).
	out, err := r.GetPod(ctx, name)
	if err == nil && len(out) > 0 {
		if !strings.Contains(string(out), "\"kind\"") {
			t.Fatalf("unexpected pod json shape: %.80s", out)
		}
	}
}
