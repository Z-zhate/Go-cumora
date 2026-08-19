package computer

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestPrepareAgentHome ensures the per-agent home is assembled with the
// persona CLAUDE.md, .claude/settings.json, memory/MEMORY.md skeleton,
// and workspace/ dir — idempotent (never overwrites user edits).
func TestPrepareAgentHome(t *testing.T) {
	root := t.TempDir()
	home, err := PrepareAgentHome(root, AgentPersona{ID: "agent-a", Name: "Aria", Role: "designer"})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(home) != "agent-a" {
		t.Fatalf("home = %q", home)
	}
	claude, err := os.ReadFile(filepath.Join(home, "CLAUDE.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(claude), "Aria") || !strings.Contains(string(claude), "designer") {
		t.Fatalf("CLAUDE.md: %q", string(claude))
	}
	settings, err := os.ReadFile(filepath.Join(home, ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(settings), "Bash") {
		t.Fatalf("settings.json: %q", string(settings))
	}
	if _, err := os.Stat(filepath.Join(home, "memory", "MEMORY.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "workspace")); err != nil {
		t.Fatal(err)
	}

	// Idempotent + preserves user edits: overwrite CLAUDE.md, re-run.
	edit := "# my custom header\n"
	if err := os.WriteFile(filepath.Join(home, "CLAUDE.md"), []byte(edit), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareAgentHome(root, AgentPersona{ID: "agent-a", Name: "Aria"}); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(filepath.Join(home, "CLAUDE.md"))
	if string(after) != edit {
		t.Fatalf("CLAUDE.md overwritten: %q", string(after))
	}
}

// TestEnsureGitRepoForCodex: the home becomes a throwaway git repo with
// one empty commit; re-run is a no-op.
func TestEnsureGitRepoForCodex(t *testing.T) {
	home := t.TempDir()
	if err := EnsureGitRepoForCodex(home); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".git")); err != nil {
		t.Fatalf(".git missing: %v", err)
	}
	// Idempotent.
	if err := EnsureGitRepoForCodex(home); err != nil {
		t.Fatalf("second call: %v", err)
	}
}

// TestShellShimAndRuntimeToken: the shim script references the token
// path + runtime base; WriteRuntimeToken stores the JWT readable.
func TestShellShimAndRuntimeToken(t *testing.T) {
	home := t.TempDir()
	tokPath := filepath.Join(home, "bin", ".runtime-token")
	if err := os.MkdirAll(filepath.Dir(tokPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteRuntimeToken(tokPath, "jwt-abc"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(tokPath)
	if err != nil || string(raw) != "jwt-abc" {
		t.Fatalf("token: %q err=%v", raw, err)
	}
	shim := ShellShim("http://127.0.0.1:8787", tokPath)
	if !strings.Contains(shim, "runtime/cli") || !strings.Contains(shim, tokPath) {
		t.Fatalf("shim: %q", shim)
	}
}

// TestOrchestratorFuseAdmissionGate: with a FuseSampler at 95%
// utilization, EnsurePod refuses before applying; after a successful
// spawn the sampler bumps used (10s TTL keeps it visible).
func TestOrchestratorFuseAdmissionGate(t *testing.T) {
	fr := &fakeRunner{}
	// 10 slots, 9 running → 90% → refused (threshold < 0.90).
	o := NewOrchestrator(fr, 2, 5*time.Second)
	o.Fuse = &FuseSampler{Fetch: func(context.Context) (string, string, error) {
		return `{"items":[{"status":{"capacity":{"devic.es/fuse":"10"}}}]}`,
			`{"items":[{"status":{"phase":"Running"}},{"status":{"phase":"Running"}},{"status":{"phase":"Running"}},{"status":{"phase":"Running"}},{"status":{"phase":"Running"}},{"status":{"phase":"Running"}},{"status":{"phase":"Running"}},{"status":{"phase":"Running"}},{"status":{"phase":"Running"}}]}`,
			nil
	}}
	err := o.EnsurePod(context.Background(), "a", []byte("manifest"))
	if err == nil || !strings.Contains(err.Error(), "fuse admission refused") {
		t.Fatalf("ensurePod at 90%%: err=%v", err)
	}
	if len(fr.applied) != 0 {
		t.Fatal("apply must not run when refused")
	}

	// Below threshold: apply runs + used bumps.
	o2 := NewOrchestrator(fr, 2, 5*time.Second)
	o2.Fuse = &FuseSampler{Fetch: func(context.Context) (string, string, error) {
		return `{"items":[{"status":{"capacity":{"devic.es/fuse":"10"}}}]}`,
			`{"items":[{"status":{"phase":"Running"}}]}`,
			nil
	}}
	if err := o2.EnsurePod(context.Background(), "b", []byte("m2")); err != nil {
		t.Fatalf("ensurePod below threshold: %v", err)
	}
	u := o2.Fuse.Sample(context.Background())
	if u.Used != 2 { // 1 fetched + 1 bumped
		t.Fatalf("used after bump = %d, want 2", u.Used)
	}
	if len(fr.applied) != 1 {
		t.Fatalf("applied = %d, want 1", len(fr.applied))
	}
}
