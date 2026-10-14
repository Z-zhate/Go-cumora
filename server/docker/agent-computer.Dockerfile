# cgpool-agent-computer — the per-agent pod image.
#
# Inside the pod two processes run:
#   1. /usr/local/bin/cgpool-fuse — mounts the agent's slice of
#      `agent_workspace` from Postgres at /workspace, via FUSE. The
#      agent's persona dir, memory, skills, scratch — all on the FS,
#      backed by DB rows.
#   2. node /app/agent-computer.cjs — the agent loop. Connects to the
#      cgpool server's /runtime/wake-stream over SSE, processes wakes,
#      idle-times-out and exits cleanly when there's no work.
#
# Build (from repo root, AFTER running build-agent-bundle.mjs):
#   docker build \
#     -f server/docker/agent-computer.Dockerfile \
#     -t quay.io/yetoneful/cgpool-agent-computer:dev \
#     .
#
# OrbStack auto-loads images into its bundled K8s; no `docker push`
# needed locally. Push only when promoting to a real cluster.

# ─── stage 0: uv binary, pulled from Astral's official multi-arch image ─
# Declared as a real stage so we can `COPY --from=uv-stage` later. The
# ARG has to live in the global scope (above all FROM lines) for Docker
# to expand it on the FROM directive — otherwise we'd hit "variable
# expansion is not supported for --from".
ARG UV_VERSION=0.5.13
FROM ghcr.io/astral-sh/uv:${UV_VERSION} AS uv-stage

# ─── stage 1: build cgpool-fuse (Go) ────────────────────────────────
FROM golang:1.24-bookworm AS fuse-build

WORKDIR /src
COPY agent-fuse/go.mod agent-fuse/go.sum* ./
RUN GOPROXY=https://proxy.golang.org,direct go mod download
COPY agent-fuse/ ./
RUN GOPROXY=https://proxy.golang.org,direct CGO_ENABLED=0 GOOS=linux go build \
      -ldflags="-s -w" \
      -o /out/cgpool-fuse \
      .

# ─── stage 2: the runtime image ─────────────────────────────────────
FROM node:20-bookworm-slim

# tini    — PID-1 reaper / signal forwarder
# curl / wget — used by the in-pod `cgpool` shim + OpenCLI extension fetch
# fuse3   — userspace FUSE: /sbin/mount.fuse3 + /bin/fusermount3
# bash — required by the runtime bash tool (`spawn('bash', ['-c', ...])`)
# git / ripgrep / jq — native-tool surface for the agent
# python3 / python3-pip — for skill bundles that ship python scripts
# ffmpeg  — media transcoding (agents do A/V work via bash)
# ca-certificates — TLS to OpenAI and the cgpool server
# chromium + chromium-driver — agent-driven browser (under Xvfb)
# xvfb + xauth — virtual X display so Chromium can run "headed" without
#   a real GPU. OpenCLI requires a real Chrome extension context — pure
#   headless Chromium doesn't load extensions, so Xvfb is the cheapest
#   way to give Chromium a display server to attach to.
# fonts-* — emoji + CJK + base sans/serif so pages render correctly.
#   Without these, OpenCLI's DOM snapshots come back with tofu boxes
#   and the LLM can't tell what's on the page.
# unzip — for unpacking the OpenCLI browser-bridge extension at build time
# procps — for pgrep used by the entrypoint heartbeat
# poppler-utils — `pdftotext` for PDF attachment text extraction
#   (server/src/agents/turn.ts readTextAttachment). Native on purpose: the
#   in-process pdfjs alternative needs a canvas/DOMMatrix polyfill plus CJK
#   cMap data, none of which belong in this image.
RUN sed -i 's|deb.debian.org|mirrors.aliyun.com|g' /etc/apt/sources.list.d/debian.sources 2>/dev/null || \
    sed -i 's|deb.debian.org|mirrors.aliyun.com|g' /etc/apt/sources.list 2>/dev/null; \
    apt-get update \
  && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
       tini \
       bash \
       curl \
       wget \
       fuse3 \
       git \
       ripgrep \
       jq \
       python3 \
       python3-pip \
       ffmpeg \
       ca-certificates \
       chromium \
       chromium-driver \
       xvfb \
       xauth \
       fonts-noto-core \
       fonts-noto-cjk \
       fonts-noto-color-emoji \
       unzip \
       procps \
       poppler-utils \
  && rm -rf /var/lib/apt/lists/*

# ─── Report generation deps: python-docx + openpyxl ───────────────────
# The pr-report-writer / pr-compliance-review skills render .docx reports and
# .xlsx tables from structured JSON through python3. Both are pure-Python and
# add ~5 MB. --break-system-packages is required because Debian's python3 is
# PEP 668 "externally managed" (no venv in the pod: scripts are invoked as
# `python3 scripts/x.py`).
#
# Offline build (no PyPI egress): pre-download the wheels and replace this
# line with
#   COPY wheels /wheels
#   RUN pip3 install --no-cache-dir --break-system-packages \
#         --no-index --find-links=/wheels python-docx==1.1.2 openpyxl==3.1.5
# See deploy/README.md.
# ─── network: mirrors + proxy (build-time only — never baked into the image) ──
# Builds behind a slow link stall for tens of minutes on the default registries.
# Both knobs are ARGs on purpose: turning them into ENV would leak into the
# running pod and break its own outbound calls (the pod has no host proxy).
#
#   NPM_REGISTRY  npm tarball registry. Defaults to the npmmirror CN mirror;
#                 override with --build-arg NPM_REGISTRY=https://registry.npmjs.org
#   GITHUB_PROXY  curl proxy for github.com release downloads (yt-dlp,
#                 opencli-extension). Empty = direct. On a host with a local
#                 proxy use e.g. --build-arg GITHUB_PROXY=http://host.docker.internal:7890
#
# Declared here (below the long apt layer) so changing either arg does not
# invalidate the apt/image cache and re-download the whole toolchain.
ARG NPM_REGISTRY=https://registry.npmmirror.com
ARG GITHUB_PROXY=

RUN pip3 install --no-cache-dir --break-system-packages \
      python-docx==1.1.2 \
      openpyxl==3.1.5 \
  && python3 -c "import docx, openpyxl; print('docx', docx.__version__ if hasattr(docx,'__version__') else 'ok', 'openpyxl', openpyxl.__version__)"

# ─── uv: Astral's Rust-built Python package/project manager ───────────
# Bundled because skill packages and many agent scripts assume `uv` for
# venv + dependency resolution. Sourced from the named `uv-stage` at
# the top of the file (Docker requires a real stage reference rather
# than a templated image:tag inside COPY --from).
COPY --from=uv-stage /uv /uvx /usr/local/bin/

# ─── yt-dlp: media-extraction CLI for YouTube + 1000s of other sites ──
# The agent's bash tool uses it for "summarise this video" / "pull the
# transcript" flows. The single-file standalone is a Python zipapp; it
# only needs python3 (already installed above) and ffmpeg (also above)
# to do A/V postprocessing. Pinned for reproducibility — bump when a
# new extractor fix is needed.
ARG YT_DLP_VERSION=2026.03.17
RUN curl -fsSL -x "${GITHUB_PROXY}" "https://github.com/yt-dlp/yt-dlp/releases/download/${YT_DLP_VERSION}/yt-dlp" \
      -o /usr/local/bin/yt-dlp \
  && chmod +x /usr/local/bin/yt-dlp

# ─── OpenCLI: CLI binary + browser-bridge extension ───────────────────
# We pin both versions so a release of either project can't surprise us
# mid-deploy. Update by bumping these two ARGs and rebuilding the image.
ARG OPENCLI_CLI_VERSION=1.8.0
ARG OPENCLI_EXTENSION_VERSION=1.0.15

# Global install of @jackwener/opencli — gives us the `opencli` binary on
# PATH for the in-pod agent. Daemon auto-starts on first use; the agent
# entrypoint also primes it eagerly so the first browser call has no
# Claude Code CLI — PINNED. stream-json event shapes, flag surface and root/
# bypass behavior change between releases; bump deliberately. 2.1.259 is the
# first release with --permission-prompts, which the in-pod claude engine needs
# because pods run as root and --dangerously-skip-permissions is rejected for
# root (residual permission prompts must become clean denials, not hangs).
ARG CLAUDE_CODE_VERSION=2.1.259
ARG CODEX_CLI_VERSION=0.153.4
RUN npm install -g --registry="${NPM_REGISTRY}" "@jackwener/opencli@${OPENCLI_CLI_VERSION}" \
 && npm install -g --registry="${NPM_REGISTRY}" "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}" \
 && npm install -g --registry="${NPM_REGISTRY}" "@openai/codex@${CODEX_CLI_VERSION}"

# Bundle the OpenCLI browser-bridge extension. Chrome needs the unpacked
# extension directory passed via --load-extension, so we unzip at build
# time and keep the directory under /opt/opencli-extension. Picked the
# asset filename out of the v${OPENCLI_CLI_VERSION} release; if the
# release bumps the extension version, update OPENCLI_EXTENSION_VERSION
# above accordingly.
RUN mkdir -p /opt/opencli-extension \
  && curl -fsSL -x "${GITHUB_PROXY}" "https://github.com/jackwener/opencli/releases/download/v${OPENCLI_CLI_VERSION}/opencli-extension-v${OPENCLI_EXTENSION_VERSION}.zip" -o /tmp/opencli-ext.zip \
  && unzip -q /tmp/opencli-ext.zip -d /opt/opencli-extension \
  && rm /tmp/opencli-ext.zip \
  && ls /opt/opencli-extension

# ─── claude + minimax MCP pre-cache ───────────────────────────────────
# Pod 内 claude/codex 均需此 MCP 以支持联网搜索（web_search/understand_image）。
RUN uvx --with "mcp[cli]<2.0" minimax-coding-plan-mcp --help 2>&1 | head -20 || true

# ─── Skills: host 68 skills → image /opt/skills ─────────────────────────
# 本机 ~/.claude/skills + ~/.cc-switch/skills 已聚合至 server/docker/skills-cache，
# 镜像构建时 COPY；容器启动时 entrypoint 将 /root/.claude/skills 软链到
# /opt/skills，Claude Code 即可原生发现全部 skills（无需逐 pod 拷贝）。
COPY server/docker/skills-cache /opt/skills

# ─── Skills (2/2): server-go/docker/skills-cache → /opt/skills-go ───────
# The cgpool-native (server-go) skill set lives in its own tree. Claude Code
# only reads ONE skills root, so entrypoint merges this into /opt/skills
# (no-clobber) before the /root/.claude/skills symlink is created; codex
# picks it up via agenthome's `cp -rn /opt/skills/.` into .codex/skills.
COPY server-go/docker/skills-cache /opt/skills-go

# ─── Claude Code config defaults: /opt/claude-home ──────────────────
# Seeded into /root/.claude by agent-entrypoint at container start
# (no-clobber): global CLAUDE.md + permission pre-approval. Skills stay at
# /opt/skills and are exposed via a /root/.claude/skills symlink.
COPY server/docker/claude-home /opt/claude-home


# The CJS bundle (esbuild output) — agent loop entry: pod-agent.ts.
COPY dist/agent/agent-computer.cjs /app/agent-computer.cjs

# The FUSE driver built in stage 1.
COPY --from=fuse-build /out/cgpool-fuse /usr/local/bin/cgpool-fuse

# The shell shim agents invoke via bash → forwards argv to /runtime/cli.
COPY server/docker/agent-computer-cgpool.sh /usr/local/bin/cgpool
# Browser ergonomics wrapper. Agents call `cgpool-web search/read` for
# the two common cases; anything richer goes through `opencli browser`
# directly. Stays in /usr/local/bin so bash finds it via PATH.
COPY server/docker/agent-computer-cgpool-web.sh /usr/local/bin/cgpool-web
RUN chmod +x /usr/local/bin/cgpool /usr/local/bin/cgpool-web /usr/local/bin/cgpool-fuse

# Entrypoint: mount FUSE first, then exec the agent loop.
COPY server/docker/agent-computer-entrypoint.sh /usr/local/bin/agent-entrypoint
RUN chmod +x /usr/local/bin/agent-entrypoint

# Timezone: Asia/Shanghai for every agent process. All humans reading the
# chat are in CN; pod crons, `date`, Node Date/Intl, and LLM-generated
# timestamps must agree with them. TZ alone suffices (debian-slim ships
# zoneinfo in base); no tzdata install needed.
ENV TZ=Asia/Shanghai
# Env contract — orchestrator injects all of these at pod-spawn time:
#   CGPOOL_AGENT_ID            which agent to wake
#   CGPOOL_AGENT_RUNTIME_URL   server origin (e.g. http://host.docker.internal:5181/runtime)
#   CGPOOL_AGENT_RUNTIME_TOKEN signed JWT pinning agentId + companyId
#   CGPOOL_PG_URL              postgres://agent_<id>:<pw>@…/cgpool  (FUSE backend)
#   CGPOOL_AGENT_IDLE_MS       ms before the Pod idle-times-out and exits
#   OPENAI_API_KEY             agent's LLM key
ENV CGPOOL_RUNTIME_CLIENT=http \
    NODE_ENV=production \
    DISPLAY=:99 \
    OPENCLI_EXTENSION_DIR=/opt/opencli-extension \
    CHROME_PROFILE_DIR=/opt/chrome-profile \
    CHROMIUM_BIN=/usr/bin/chromium \
    LANG=C.UTF-8 \
    LC_ALL=C.UTF-8 \
    DISABLE_AUTOUPDATER=1 \
    DISABLE_TELEMETRY=1 \
    CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 \
    CLAUDE_CODE_DISABLE_TERMINAL_TITLE=1 \
    API_TIMEOUT_MS=3000000 \
    MCP_TIMEOUT=60000

ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/agent-entrypoint"]
