// Per-agent home directory assembly (engine.ts seedHome / daemon.ts
// per-agent dirs parity): each agent owns a private dir under
// AGENTS_ROOT with a persona CLAUDE.md, .claude/settings.json (bash
// without prompts), and a memory/ skeleton with MEMORY.md index.
package computer

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// AgentPersona is the minimal persona row seedHome needs.
type AgentPersona struct {
	ID   string
	Name string
	Role string
}

// PrepareAgentHome ensures the agent's home dir exists with:
//   - CLAUDE.md (persona header, written only if absent)
//   - .claude/settings.json (allow Bash — shim runs without prompts)
//   - memory/MEMORY.md index skeleton
//
// Returns the home path. Idempotent; never overwrites user edits.
func PrepareAgentHome(root string, p AgentPersona) (string, error) {
	home := filepath.Join(root, p.ID)
	if err := os.MkdirAll(home, 0o755); err != nil {
		return "", fmt.Errorf("agent home: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".claude", "skills"), 0o755); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Join(home, "memory"), 0o755); err != nil {
		return "", err
	}
	// CLAUDE.md persona header (PERSONA_HEADER parity, short form).
	claudeMd := filepath.Join(home, "CLAUDE.md")
	if _, err := os.Stat(claudeMd); os.IsNotExist(err) {
		header := "# " + p.Name
		if p.Role != "" {
			header += " — " + p.Role
		}
		header += "\n\n" +
			"You are **" + p.Name + "**, a member of a team that collaborates in Cgpool (a team chat).\n" +
			"This directory is your private home and your working directory — it persists across wakes.\n" +
			"- `memory/` — your durable memory. To remember something across wakes you MUST write a file here and add a one-line pointer in `memory/MEMORY.md`.\n" +
			"- `notes/` — scratch notes and drafts.\n" +
			"- `.claude/skills/` — your skills.\n" +
			"- `workspace/` — **put all project files and scratch here**.\n\n" +
			"Use the `cgpool` command-line tool to act in Cgpool.\n"
		if err := os.WriteFile(claudeMd, []byte(header), 0o644); err != nil {
			return "", err
		}
	}
	// settings.json: allow Bash without prompts in this isolated home.
	settings := filepath.Join(home, ".claude", "settings.json")
	if _, err := os.Stat(settings); os.IsNotExist(err) {
		if err := os.WriteFile(settings, []byte(`{"permissions":{"allow":["Bash"]}}`), 0o644); err != nil {
			return "", err
		}
	}
	// memory/MEMORY.md index skeleton.
	memIdx := filepath.Join(home, "memory", "MEMORY.md")
	if _, err := os.Stat(memIdx); os.IsNotExist(err) {
		body := "# Memory Index\n\n" +
			"One line per memory file, newest first:\n\n" +
			"(empty — write your first memory to `memory/<topic>.md` and add a pointer here)\n"
		if err := os.WriteFile(memIdx, []byte(body), 0o644); err != nil {
			return "", err
		}
	}
	// workspace/ dir for project files.
	if err := os.MkdirAll(filepath.Join(home, "workspace"), 0o755); err != nil {
		return "", err
	}
	// Sync host skills (/opt/skills) into agent homes (best-effort).
	if _, err := os.Stat("/opt/skills"); err == nil {
		_ = exec.Command("sh", "-c", "cp -rn /opt/skills/. "+filepath.Join(home, ".claude", "skills")+"/ 2>/dev/null; mkdir -p "+filepath.Join(home, ".codex", "skills")+" && cp -rn /opt/skills/. "+filepath.Join(home, ".codex", "skills")+"/ 2>/dev/null || true").Run()
		if _, err := os.Stat(filepath.Join(home, "AGENTS.md")); os.IsNotExist(err) {
			_ = os.WriteFile(filepath.Join(home, "AGENTS.md"), []byte("# "+p.Name+" — "+p.Role+"\n"), 0o644)
		}
	}
	return home, nil
}
// EnsureGitRepoForCodex makes the home a throwaway git repo (app-server
// requires one). Init + ONE empty commit only — never stages operator
// files (engine.ts ensureGitRepoForCodex parity). Best-effort.
func EnsureGitRepoForCodex(home string) error {
	if _, err := os.Stat(filepath.Join(home, ".git")); err == nil {
		return nil
	}
	if err := runGit(home, "init"); err != nil {
		return err
	}
	return runGit(home, "-c", "user.name=cgpool", "-c", "user.email=cgpool@local", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "cgpool init")
}

func runGit(home string, args ...string) error {
	cmd := gitCommand(home, args...)
	return cmd.Run()
}

// ShellShim describes the per-agent `cgpool` shim the daemon installs
// (bin/.runtime-token + PATH shim so the engine's bash calls land on
// the server /runtime surface). Returns the shim script text.
func ShellShim(runtimeBase, tokenPath string) string {
	return `#!/bin/sh
# cgpool shim — forwards CLI argv to the server /runtime/cli with the
# per-agent JWT. The engine's bash tool calls ` + "`cgpool ...`" + ` and this
# shim handles auth + transport.
TOKEN=$(cat "` + tokenPath + `" 2>/dev/null)
if [ -z "$TOKEN" ]; then
  echo "cgpool: no runtime token (run the daemon once to mint it)" >&2
  exit 1
fi
PAYLOAD=$(printf '%s' "$@" | base64)
curl -s -X POST "` + runtimeBase + `/runtime/cli" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  --data "{\"argv\":$PAYLOAD}"
echo
`
}

// WriteRuntimeToken stores the per-agent JWT where the shim reads it.
func WriteRuntimeToken(tokenPath, token string) error {
	return os.WriteFile(tokenPath, []byte(token), 0o600)
}

var _ = strings.TrimSpace

// gitCommand is split out for test injection (os/exec wrapper).
var gitCommand = func(home string, args ...string) *exec.Cmd {
	cmd := exec.Command("git", args...)
	cmd.Dir = home
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	return cmd
}
