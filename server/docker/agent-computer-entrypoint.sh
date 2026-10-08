#!/bin/sh
# cgpool-agent-computer entrypoint.
#
# Brings up the agent's runtime in dependency order, then execs the
# long-running agent loop:
#
#   1. Xvfb on :99           — virtual X display for Chromium
#   2. Chromium               — loaded with the OpenCLI browser-bridge
#                               extension; --user-data-dir on the PVC so
#                               cookies / login state survive pod restarts
#   3. opencli daemon         — local bridge (port 19825) the agent uses
#                               via `opencli browser ...` to drive Chromium
#   4. cgpool-fuse on /workspace — agent's per-agent slice of the DB-FS
#   5. node /app/agent-computer.cjs — the agent loop
#
# All side processes are backgrounded; the agent loop holds the wait
# slot so PID 1 (tini) sees a single "real" foreground child. On SIGTERM
# we forward to every side process and give them time to exit cleanly
# before SIGKILL takes over.
set -eu

: "${CGPOOL_AGENT_RUNTIME_URL:?CGPOOL_AGENT_RUNTIME_URL not set — orchestrator should inject it}"
: "${CGPOOL_AGENT_RUNTIME_TOKEN:?CGPOOL_AGENT_RUNTIME_TOKEN not set — orchestrator should inject it}"

CHROME_PROFILE_DIR="${CHROME_PROFILE_DIR:-/opt/chrome-profile}"
OPENCLI_EXTENSION_DIR="${OPENCLI_EXTENSION_DIR:-/opt/opencli-extension}"
CHROMIUM_BIN="${CHROMIUM_BIN:-/usr/bin/chromium}"
DISPLAY="${DISPLAY:-:99}"
export DISPLAY

mkdir -p /workspace "$CHROME_PROFILE_DIR"

# Stale Chromium singleton locks. Chromium's profile lock symlinks
# (SingletonLock / SingletonCookie / SingletonSocket) are written
# directly into --user-data-dir and reference the original
# container's hostname + pid. When the previous pod was killed
# without a clean shutdown (kubelet SIGKILL, OOM, node reboot, etc.)
# these symlinks survive on the PVC and the next pod's Chromium
# refuses to attach to the profile ("appears to be in use by
# another Chromium process … on another computer"). Sweeping them
# at startup is safe: by the time we get here, no Chromium is
# running in THIS pod, and the file lock would have been our own
# previous pod's anyway.
rm -f "$CHROME_PROFILE_DIR/SingletonLock" \
      "$CHROME_PROFILE_DIR/SingletonCookie" \
      "$CHROME_PROFILE_DIR/SingletonSocket" 2>/dev/null || true

# ─── 1. Xvfb ──────────────────────────────────────────────────────────
# 1280x800x24 — enough headroom for any normal site layout. -ac disables
# host access checks (we're the only X client). RANDR + GLX shut up
# Chromium's "where's my display" warnings. Logs go to /tmp so they
# don't drown stdout.
Xvfb "$DISPLAY" -screen 0 1280x800x24 -ac +extension RANDR +extension GLX -nolisten tcp >/tmp/xvfb.log 2>&1 &
XVFB_PID=$!

# Wait for the X display to be live before launching anything that
# expects it. Without this race, Chromium's startup occasionally races
# Xvfb and bails with "cannot open display". Cap at 5s — Xvfb usually
# comes up in <500ms and a longer wait just delays the agent loop.
i=0
while [ $i -lt 50 ]; do
  if [ -e "/tmp/.X${DISPLAY#:}-lock" ]; then break; fi
  sleep 0.1
  i=$((i + 1))
done

# ─── 2. Chromium ──────────────────────────────────────────────────────
# Flags rationale:
#   --no-sandbox + --disable-setuid-sandbox — Chromium's sandbox requires
#     either a setuid helper or user namespaces, neither of which we can
#     reliably get inside a K8s pod (even with CAP_SYS_ADMIN). The pod
#     itself is the security boundary.
#   --disable-dev-shm-usage — /dev/shm is tiny in containers by default
#     and Chromium loves OOMing on it. Forces tmpfs-on-disk fallback.
#   --no-first-run / --no-default-browser-check / --disable-default-apps
#     — skip every interactive welcome screen.
#   --remote-debugging-port=9222 — OpenCLI's daemon talks CDP to this
#     port. Bound to localhost only (default for Chromium).
#   --user-data-dir on the PVC mount — cookies, history, login state,
#     extension storage all survive pod restarts.
#   --load-extension — points at the unpacked OpenCLI extension baked
#     into the image. The extension persists its state inside
#     --user-data-dir, so settings survive too.
"$CHROMIUM_BIN" \
  --no-sandbox \
  --disable-setuid-sandbox \
  --disable-dev-shm-usage \
  --disable-gpu \
  --no-first-run \
  --no-default-browser-check \
  --disable-default-apps \
  --disable-features=Translate,MediaRouter \
  --remote-debugging-port=9222 \
  --user-data-dir="$CHROME_PROFILE_DIR" \
  --load-extension="$OPENCLI_EXTENSION_DIR" \
  --window-size=1280,800 \
  about:blank \
  >/tmp/chromium.log 2>&1 &
CHROME_PID=$!

# ─── 3. OpenCLI daemon ────────────────────────────────────────────────
# Daemon auto-starts on first CLI invocation, but priming it eagerly
# means the first `opencli browser ...` call doesn't pay the spin-up
# cost. Failure to start here is non-fatal — the CLI will try again
# on demand.
(opencli doctor >/tmp/opencli-doctor.log 2>&1 || true) &

# ─── 4. cgpool-fuse ───────────────────────────────────────────────────
/usr/local/bin/cgpool-fuse \
  "$CGPOOL_AGENT_RUNTIME_URL" \
  "$CGPOOL_AGENT_RUNTIME_TOKEN" \
  /workspace &
FUSE_PID=$!

# Shutdown forwarder. Kills every side process in reverse-bringup
# order with a 6s grace per group, then SIGKILL fallback. The agent
# loop itself shuts down via its own signal handling; we get here on
# pod terminate OR after the agent loop exits.
shutdown() {
  echo "[entrypoint] shutdown: fuse=$FUSE_PID chrome=$CHROME_PID xvfb=$XVFB_PID"
  for pid in "$FUSE_PID" "$CHROME_PID" "$XVFB_PID"; do
    [ -n "$pid" ] || continue
    kill -TERM "$pid" 2>/dev/null || true
  done
  for _ in 1 2 3 4 5 6 7 8 9 10 11 12; do
    alive=0
    for pid in "$FUSE_PID" "$CHROME_PID" "$XVFB_PID"; do
      [ -n "$pid" ] || continue
      if kill -0 "$pid" 2>/dev/null; then alive=1; break; fi
    done
    [ "$alive" -eq 0 ] && return
    sleep 0.5
  done
  echo "[entrypoint] side processes didn't exit in 6s, SIGKILL"
  for pid in "$FUSE_PID" "$CHROME_PID" "$XVFB_PID"; do
    [ -n "$pid" ] || continue
    kill -KILL "$pid" 2>/dev/null || true
  done
}
trap shutdown TERM INT

# Wait up to 10s for /workspace to become a mountpoint.
i=0
while [ $i -lt 100 ]; do
  if mountpoint -q /workspace 2>/dev/null; then break; fi
  sleep 0.1
  i=$((i + 1))
done

if ! mountpoint -q /workspace 2>/dev/null; then
  echo "[entrypoint] warning: /workspace did not become a FUSE mountpoint within 10s"
else
  echo "[entrypoint] /workspace mounted via cgpool-fuse"
fi

# ─── 4.5 Claude Code home seeding ─────────────────────────────────────
# Idempotent + no-clobber: a file the agent (or a previous container on this
# pod) already wrote always wins over the baked default. Unconditional —
# manual `kubectl exec … claude` and smoke pods get the same surface as the
# engine=claude turn loop. Skills stay at /opt/skills (baked); ~/.claude/skills
# is a symlink so the CLI discovers them without a 166MB per-pod copy.
mkdir -p /root/.claude
# Merge the cgpool-native skill tree (server-go/docker/skills-cache → /opt/skills-go)
# into the single root Claude Code reads. No-clobber, best-effort: the v1 tree
# in /opt/skills always wins on a name clash. Runs BEFORE the symlink below so
# both `engine=claude` (symlink) and codex (agenthome copies /opt/skills/.)
# see the same set.
if [ -d /opt/skills-go ]; then cp -rn /opt/skills-go/. /opt/skills/ 2>/dev/null || true; fi
[ -f /root/.claude/settings.json ] || cp /opt/claude-home/settings.json /root/.claude/settings.json
[ -f /root/.claude/CLAUDE.md ]     || cp /opt/claude-home/CLAUDE.md /root/.claude/CLAUDE.md
[ -e /root/.claude/skills ]        || ln -sfn /opt/skills /root/.claude/skills
# User-scope MCP servers + state gates. Claude Code expands ${VAR} and
# ${VAR:-default} in mcpServers command/args/env at load time, so the
# MINIMAX_API_KEY never lands in a file baked into an image. The jq program
# is single-quoted: the shell must NOT expand these — the literal ${...}
# text is what claude reads.
if [ ! -f /root/.claude.json ]; then
  jq -n '{
    hasCompletedOnboarding: true,
    projects: { "/workspace": { hasTrustDialogAccepted: true } },
    mcpServers: {
      minimax: {
        type: "stdio",
        command: "uvx",
        args: ["--with", "mcp[cli]<2.0", "minimax-coding-plan-mcp"],
        env: {
          MINIMAX_API_HOST: "${MINIMAX_API_HOST:-https://api.minimaxi.com}",
          MINIMAX_API_KEY: "${MINIMAX_API_KEY:-}"
        }
      }
    }
  }' > /root/.claude.json
fi
# Model-tier mapping: a third-party Anthropic-compatible endpoint must resolve
# EVERY tier, otherwise background haiku-tier calls (title generation etc.)
# ask for real Anthropic model ids the gateway doesn't serve. Local setups do
# the same: all tiers → the one model the endpoint actually serves.
if [ -n "${ANTHROPIC_MODEL:-}" ]; then
  : "${ANTHROPIC_DEFAULT_OPUS_MODEL:=$ANTHROPIC_MODEL}"
  : "${ANTHROPIC_DEFAULT_SONNET_MODEL:=$ANTHROPIC_MODEL}"
  : "${ANTHROPIC_DEFAULT_HAIKU_MODEL:=$ANTHROPIC_MODEL}"
  : "${ANTHROPIC_SMALL_FAST_MODEL:=$ANTHROPIC_MODEL}"
  export ANTHROPIC_DEFAULT_OPUS_MODEL ANTHROPIC_DEFAULT_SONNET_MODEL \
         ANTHROPIC_DEFAULT_HAIKU_MODEL ANTHROPIC_SMALL_FAST_MODEL
fi
# Documented onboarding skip (hasCompletedOnboarding above is belt-and-braces).
export IS_DEMO="${IS_DEMO:-1}"
echo "[entrypoint] claude home seeded ($(ls /root/.claude/skills 2>/dev/null | wc -l | tr -d ' ') skills, mcp=minimax)"

# ─── 4.6 Codex home seeding (minimax MCP + gateway model provider) ─────
# Codex reads $CODEX_HOME/config.toml. Unlike Claude Code, Codex does NOT
# expand ${VAR} in mcp_servers env values, so bake the literal values here —
# at pod start the server has already injected MINIMAX_API_HOST / MINIMAX_API_KEY
# into the pod env (server-go podUserConfig). No-clobber: an existing
# config.toml (auth, model overrides) always wins.
# The [model_providers.sub2api] block pins codex to the gateway over plain
# HTTPS: codex ≥0.15x defaults to a WebSocket Responses transport the gateway
# doesn't speak (hangs in reconnect loops), so supports_websockets=false.
# The model name stays a gateway-side alias (CODEX_MODEL, default gpt-6-astra)
# so switching backends in sub2api needs no pod change. The gateway key itself
# is never baked — codex reads it live from $OPENAI_API_KEY via env_key.
if [ ! -f /root/.codex/config.toml ]; then
  mkdir -p /root/.codex
  cat > /root/.codex/config.toml <<EOF_TOML
model = "${CODEX_MODEL:-gpt-6-astra}"
model_provider = "sub2api"

[mcp_servers.minimax]
command = "uvx"
args = ["--with", "mcp[cli]<2.0", "minimax-coding-plan-mcp"]
env = { MINIMAX_API_HOST = "${MINIMAX_API_HOST:-https://api.minimaxi.com}", MINIMAX_API_KEY = "${MINIMAX_API_KEY:-}" }

[model_providers.sub2api]
name = "sub2api"
base_url = "${CODEX_BASE_URL:-http://host.docker.internal:8300/v1}"
env_key = "OPENAI_API_KEY"
wire_api = "responses"
supports_websockets = false
EOF_TOML
fi
echo "[entrypoint] codex home seeded (mcp=minimax, provider=sub2api)"

# Codex discovers skills under $CODEX_HOME/skills — and with CODEX_HOME unset
# (the managed-pod case) that resolves to ~/.codex/skills. agenthome.go does a
# no-clobber copy for BYOA agent homes; a managed pod needs this here or
# engine=codex turns see zero skills even though /opt/skills is fully
# populated. Symlink, not copy: /root is ephemeral per pod, /opt/skills is
# already baked (same trick as the Claude skills root above).
[ -e /root/.codex/skills ] || ln -sfn /opt/skills /root/.codex/skills
echo "[entrypoint] codex skills seeded ($(ls /root/.codex/skills 2>/dev/null | wc -l | tr -d ' ') skills)"

# ─── 5. agent loop ────────────────────────────────────────────────────
# Background it so we can keep handling SIGTERM (forwarded above) when
# the pod terminates.
node /app/agent-computer.cjs &
LOOP_PID=$!
wait $LOOP_PID
LOOP_EXIT=$?

shutdown
exit $LOOP_EXIT
