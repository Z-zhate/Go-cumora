# 启动说明（前端 / 后端 / k3s）

> 基线：`Go 后端 :8787` + `Vite 前端 :5180` + `k3s orbstack`。Node 后端 `:5181` 已保留为对比，切 Go 时以 `8787` 为准。

## 0. 前置

```bash
# 依赖（Homebrew / OrbStack 已提供 Postgres+Redis）
docker ps  # cgpool-postgres :5432 / cgpool-redis :6380 需 Up
kubectl config get-contexts  # 需含 orbstack
node -v # >=20
go version # 1.24 (GOTOOLCHAIN=auto)
```

`.env` 在仓库根，关键键：
```
PORT=5181                # Node 默认，Go 用 ADDR=:8787
DATABASE_URL=postgres://postgres:postgres@localhost:5432/cgpool
REDIS_URL=redis://localhost:6380
OPENAI_API_KEY / OPENAI_BASE_URL / OPENAI_MODEL
ANTHROPIC_BASE_URL=https://api.minimaxi.com/anthropic
ANTHROPIC_AUTH_TOKEN=sk-cp-...   # 统一注入所有用户 Pod，见 .env.example:43
ANTHROPIC_MODEL=minimax-m2.5
ANTHROPIC_SMALL_FAST_MODEL=minimax-m2.5
RUNTIME_JWT_SECRET=dev-agent-runtime-secret-do-not-use-in-prod
```

首次建库：`createdb -h localhost cgpool`，表由 `npm run migrate` 或 Go `EnsureSchema` 幂等创建。

## 1. 后端

### Go（主路径，:8787）
```bash
# 方式 A：VS Code 调试（推荐）
# Run and Debug -> "Go: server (local :8787)"  (.vscode/launch.json:15 ADDR=:8787, ENABLE_AGENT_PODS=false 默认)

# 方式 B：命令行
cd server-go
go run ./cmd/server              # 监听 :8787，日志 [boot] go server listening on :8787
# 或带 ANTHROPIC
ANTHROPIC_BASE_URL=https://api.minimaxi.com/anthropic \
ANTHROPIC_AUTH_TOKEN=sk-cp-... \
ANTHROPIC_MODEL=minimax-m2.5 \
ANTHROPIC_SMALL_FAST_MODEL=minimax-m2.5 \
go run ./cmd/server

# 健康
curl -s http://127.0.0.1:8787/livez  # {"ok":true}
curl -s http://127.0.0.1:8787/api/auth/me -H "Authorization: Bearer <token>"  # 200/401

# 测试（本地 PG）
cd server-go && GOTOOLCHAIN=auto go test ./cmd/documents -run TestDocWSSurface -v  # 已改为本地 5432，PASS 0.06s
cd server-go && GOTOOLCHAIN=auto go test ./internal/computer -run TestAgentPodManifest -v
```

VS Code Go 调试默认 `ENABLE_AGENT_PODS=false / ENABLE_CHROME_PVC_GC=false`，要起 Pod 需在 `launch.json` 或环境改为 `true`。

### Node（对比路径，:5181）
```bash
npm install
npm run server:dev   # tsx watch server/src/index.ts -> :5181
# 或 npm run dev:all  （前端:5180 + Node 后端:5181 并发）
```

## 2. 前端

```bash
npm install
npm run dev          # vite --port 5180 --strictPort -> http://localhost:5180
# vite.config.ts:8 默认 proxy http://localhost:5181
# 切 Go 时必须：
CGPOOL_DEV_API_TARGET=http://localhost:8787 npm run dev
```

常见错：`[vite] http proxy error: /api/auth/* ECONNREFUSED` 即前端指 `5181` 而后端在 `8787`。`lsof -i :5181 -i :8787` + `curl -i http://localhost:8787/api/auth/me`（401 为正常）自检。

登录：`http://localhost:5180` 表单（用户名/邮箱+密码）或 `scripts/seed-local-test-user.mjs` 生成的 `http://localhost:5180/#token=...&companyId=personal` 快捷登录（见 `docs/LOCAL_TEST_LOGIN.md`）。样式已与 `Continue with GitHub` 对齐：`h-11 rounded-[10px] bg-[#1f2328] hover:bg-[#2a3037]`（`src/components/PasswordAuth.tsx`）。

校验：
```bash
curl -s http://localhost:8787/api/auth/register -H "Content-Type: application/json" \
  -d '{"username":"alice","email":"alice@example.com","password":"12345678"}' | jq # {token,companyId}
```

## 3. k3s（orbstack）

### 集群
```bash
kubectl --context orbstack get nodes      # Ready
kubectl --context orbstack get pods -A    # 仅 kube-system 3 Pod 为干净
```

### 镜像

| 镜像 | 用途 | 构建 |
|---|---|---|
| `quay.io/yetoneful/cgpool-agent-computer:dev` | 1Agent1Pod 全功能（FUSE / Chromium/Xvfb/OpenCLI / workspace） `server/docker/agent-computer.Dockerfile` | `bash server/docker/build-agent-image.sh`（必经此脚本：先重打 `dist/agent` 包再 `docker build`，直接 `docker build` 会装入过期包） OrbStack 自动同步到 k3s |
| `node:22-bookworm-slim + claude-code` | 烟测轻量，仅对话 `server/k8s/claude-minimax-smoke.yaml` | 无需构建，`kubectl apply` 时拉取 |

镜像内的报告生成依赖：`python-docx==1.1.2`、`openpyxl==3.1.5`（构建期 `pip3 install
--break-system-packages`，约 5 MB），供 `pr-report-writer` 在 pod 内产出 `.docx` / `.xlsx`。
**无外网的构建机**改为预下载 wheel 后走 `--no-index`：

```bash
pip3 download python-docx==1.1.2 openpyxl==3.1.5 -d server/docker/wheels
# 然后把 Dockerfile 里那条 pip3 install 换成：
#   COPY server/docker/wheels /wheels
#   RUN pip3 install --no-cache-dir --break-system-packages \
#         --no-index --find-links=/wheels python-docx==1.1.2 openpyxl==3.1.5
```

不装 `libreoffice` / `pandoc`（体积过大）：`.docx` 生成即可，`.docx → .pdf` 另行处理。

选型：每用户 AI 对话用轻量；需 Kanban/日历/浏览器/记忆协作用重镜像。当前默认重镜像（`cmd/server/main.go:177 CGPOOL_AGENT_COMPUTER_IMAGE`）。

### 1Agent1Pod 三段式（Go 已复刻 Node）

1. **唤醒才建** `agent/scheduler.WakeOne -> computer.Orchestrator.EnsurePod` (`cmd/server/main.go:132-196`)，`kubectl apply Pod` 幂等，`SafePodName(agent-xxx)`。
2. **Pod 内自退出** `CGPOOL_AGENT_IDLE_MS=3min` / `CGPOOL_AGENT_NO_WORK_MS=90s`（`orchestrator.go:79` 注入），`entrypoint.sh + pod-agent.ts` 判 `no-work-exit / idle-exit` 后 `exit 0` 进 `Succeeded`，`PVC chrome-profile 500Mi` 保留。
3. **GC 才删** `DefaultPodGCOptions{OlderThan:5min, MaxAge:24h}` (`orchestrator.go:572`)，`RunPodGC` 删 `Succeeded/Failed/Unknown`；`PVC 30天` (`RunPVCGC`)。`POST /auth/logout` 不删 Pod。

启用：
```bash
# .env 或 launch.json
ENABLE_AGENT_PODS=true
CGPOOL_AGENT_NAMESPACE=default
CGPOOL_CHROME_PROFILE_PVC=true
```

### ANTHROPIC 注入（统一）

`cmd/server/main.go:170-183` 读 `.env` 的 `ANTHROPIC_*` 注入每个 Pod 的 `env`，`orchestrator.go:97 AgentPodManifest` 按非空追加 `ANTHROPIC_BASE_URL / ANTHROPIC_AUTH_TOKEN / ANTHROPIC_MODEL / ANTHROPIC_SMALL_FAST_MODEL`。无需每用户 Secret，改 `.env` 重启 Go 即可。`server/k8s/claude-minimax-smoke.yaml` 的 `Secret claude-minimax` 仅用于烟测。

### 验证

```bash
# 建烟测 Pod（可独立于 Go）
bash scripts/test-k8s-claude-minimax.sh  # 需 Secret claude-minimax，输出 SMOKE_PASS

# 触发真 Agent Pod：前端发一条消息给任意 Agent
kubectl --context orbstack get pods -l app=cgpool-agent -w
kubectl --context orbstack logs -f agent-<agentId>  # 看 [boot] / wake

# 清理
kubectl --context orbstack get pods -A --field-selector=status.phase!=Running
kubectl --context orbstack delete pod -n default claude-minimax-smoke --ignore-not-found
kubectl --context orbstack delete pod -A --field-selector=status.phase=Succeeded --ignore-not-found
# 已清理示例：dbg-fuse/dbg-mnt* 3天前残留，已删
```

### 排障

| 现象 | 查 |
|---|---|
| `vite proxy ECONNREFUSED :5181` | 前端未带 `CGPOOL_DEV_API_TARGET=http://localhost:8787` |
| `pair invalid pairing token` | `npx cgpool agent computer --pair <code>` 未带 `--server http://localhost:8787`，打到线上库 |
| `Pod Pending PVC not found` | 先 `kubectl apply` PVC，`Role cgpool-server-agent-pods` 缺 `persistentvolumeclaims` 权限 |
| `Pod 一直 Completed 不删` | `ENABLE_AGENT_POD_GC=false` 时不扫，设 `true` 或手动删 |

## 4. 一键启动清单

```bash
docker start cgpool-postgres cgpool-redis 2>/dev/null; \
kubectl --context orbstack get nodes >/dev/null && echo "k3s ok" && \
CGPOOL_DEV_API_TARGET=http://localhost:8787 npm run dev & \
cd server-go && ANTHROPIC_BASE_URL=https://api.minimaxi.com/anthropic \
  ANTHROPIC_AUTH_TOKEN=sk-cp-... ENABLE_AGENT_PODS=true go run ./cmd/server
# 浏览器 http://localhost:5180
```
