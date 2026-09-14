# k8s/k3s 调用 Claude（MiniMax M2.5）测试

## Context

用户要在本地 k8s/k3s（OrbStack，context `orbstack`）验证「调用 claude 的方式」，模型用 MiniMax 官方 Anthropic 兼容端点：`https://api.minimaxi.com/anthropic`（用户选国内站），model 字面量 `minimax-m2.5`，key `sk-cp-Mz0jxDjT1gi94SPryWfBHTZYx332-h9eBGoY_jis8K8blvsCWpg8iRoQLh0EqnfIJm2ooBZHOUAVEkn-3h-ufvYIicVjAcVFUMBP00eVW7QQ012S5t9bEN4`。

范围（用户已选）：A) k3s 烟测 Pod：Pod 内装 `@anthropic-ai/claude-code` CLI，走 Anthropic 协议调 MiniMax；B) 给 Go 受管 Pod 通道 `AgentPodManifest` 增加可选 `ANTHROPIC_*` env 透传（不影响现有 `pod-agent.ts` 的 OpenAI Responses 路径，本任务不改该文件）。

已确认事实（本会话读到）：
- `server-go/internal/computer/orchestrator.go:61` `AgentPodManifest` 当前 env 仅 `CGPOOL_AGENT_*` + `OPENAI_API_KEY`/`OPENAI_BASE_URL`，无任何 `ANTHROPIC_*`。
- 调用点唯一：`server-go/cmd/server/main.go` 内 `sink.EnsurePodManifest` 闭包（约 132-171 行）。
- 现有测试 `server-go/internal/computer/orchestrator_test.go` 用 fakeKubectl；live 测试在 `live_k8s_test.go`（`//go:build k8s`），本任务不跑 live。

## Approach

### Part A — k3s 烟测（先做，独立可验证）

1. 新建 `server/k8s/claude-minimax-smoke.yaml`：`kind: Pod`，`metadata.name: claude-minimax-smoke`，`labels: {app: cgpool-claude-smoke}`，`restartPolicy: Never`。单容器 `claude-smoke`，`image: node:22-bookworm-slim`（`imagePullPolicy: IfNotPresent`），`envFrom: [{secretRef: {name: claude-minimax}}]`，resources requests `{cpu: 50m, memory: 128Mi}` limits `{cpu: "1", memory: 512Mi}`。`command: ["sh","-c"]`，`args` 为一段固定脚本（实现者原样照抄，逻辑如下）：
   ```
   set -uo pipefail
   npm i -g @anthropic-ai/claude-code@latest
   claude --version
   OUT="$(claude -p "用一句话回答：1+1等于几？" --model "$ANTHROPIC_MODEL" --output-format json 2>&1)" \
     || OUT="$(claude -p "用一句话回答：1+1等于几？" --model "MiniMax-M2.5" --output-format json 2>&1)"
   echo "$OUT"
   echo "$OUT" | grep -q . && echo SMOKE_PASS
   ```
   注意：不要用 `set -e`（第一次调用失败要落到 fallback 模型再试一次）；最后用 `SMOKE_PASS` 行作为脚本级成功标志。
2. 新建 `scripts/test-k8s-claude-minimax.sh`（`chmod +x`），bash `set -euo pipefail`：
   - `CTX="${CGPOOL_KUBECTL_CONTEXT:-orbstack}"`；`kubectl --context "$CTX" get nodes >/dev/null` 失败即报错退出。
   - 幂等建 Secret（key 不回显，只打印掩码 `sk-cp-****`）：
     ```
     kubectl --context "$CTX" create secret generic claude-minimax \
       --from-literal=ANTHROPIC_BASE_URL=https://api.minimaxi.com/anthropic \
       --from-literal=ANTHROPIC_AUTH_TOKEN=sk-cp-Mz0jxDjT1gi94SPryWfBHTZYx332-h9eBGoY_jis8K8blvsCWpg8iRoQLh0EqnfIJm2ooBZHOUAVEkn-3h-ufvYIicVjAcVFUMBP00eVW7QQ012S5t9bEN4 \
       --from-literal=ANTHROPIC_API_KEY=sk-cp-Mz0jxDjT1gi94SPryWfBHTZYx332-h9eBGoY_jis8K8blvsCWpg8iRoQLh0EqnfIJm2ooBZHOUAVEkn-3h-ufvYIicVjAcVFUMBP00eVW7QQ012S5t9bEN4 \
       --from-literal=ANTHROPIC_MODEL=minimax-m2.5 \
       --from-literal=ANTHROPIC_SMALL_FAST_MODEL=minimax-m2.5 \
       --dry-run=client -o yaml | kubectl apply -f -
     ```
   - 预检（Pod 外直连，快速暴露 key/域名问题）：`curl -sS -m 20 https://api.minimaxi.com/anthropic/v1/messages -H "x-api-key: $KEY" -H "anthropic-version: 2023-06-01" -H "content-type: application/json" -d '{"model":"minimax-m2.5","max_tokens":32,"messages":[{"role":"user","content":"ping"}]}'`；HTTP 非 200 时打印响应体并以明确文案退出（提示可改用 `https://api.minimax.io/anthropic` 或模型 `MiniMax-M2.5` 重试）。
   - 删除旧 Pod（`--ignore-not-found`）→ `kubectl apply -f server/k8s/claude-minimax-smoke.yaml` → 轮询 `.status.phase` 直到 `Succeeded|Failed`（超时 300s，每 5s 一次）。 
   - `Succeeded` 且 `kubectl logs` 含 `SMOKE_PASS` → 打印 `PASS`，尾部 40 行日志；否则打印日志并 `exit 1`。收尾不删 Pod（留现场给用户 `kubectl describe`）。

### Part B — 受管 Pod 透传（依赖 Part A 无，可并行；改动小）

3. `server-go/internal/computer/orchestrator.go`：给 `PodManifestOptions` 追加 4 个 string 字段 `AnthropicBaseURL / AnthropicToken / AnthropicModel / AnthropicSmallModel`（先重读 1-47 行的原 struct 再改）。`AgentPodManifest` 的 env 切片改为构建式：保留现有 8 个固定条目，随后按「非空才追加」依次加入 `ANTHROPIC_BASE_URL`、`ANTHROPIC_AUTH_TOKEN`、`ANTHROPIC_MODEL`、`ANTHROPIC_SMALL_FAST_MODEL`（空则不加，保证旧行为字节级不变）。
4. `server-go/cmd/server/main.go` 的 `sink.EnsurePodManifest` 闭包：解析 `ANTHROPIC_BASE_URL`、`ANTHROPIC_AUTH_TOKEN`（为空回退 `ANTHROPIC_API_KEY`）、`ANTHROPIC_MODEL`、`ANTHROPIC_SMALL_FAST_MODEL` 四个 env，传入 `AgentPodManifest` opts。sub2api 分支只覆盖 openai 两值，不动 anthropic。
5. `server-go/internal/computer/orchestrator_test.go` 新增 `TestAgentPodManifestAnthropicEnv`：opts 全设时 `json.Unmarshal` 后断言 4 个 env 值逐一存在；opts 全空时断言 4 个 key 均不存在。
6. `.env.example` 在 OPENAI 段后追加 4 行注释掉的可选键：`ANTHROPIC_BASE_URL` / `ANTHROPIC_AUTH_TOKEN` / `ANTHROPIC_MODEL` / `ANTHROPIC_SMALL_FAST_MODEL`，附一行注释「受管 agent Pod 的 claude 通道；不设则不注入」。不改本地 `.env`（本地 `ENABLE_AGENT_PODS=false`，不生效）。

## Critical files & anchors

- `server-go/internal/computer/orchestrator.go` — `PodManifestOptions` struct（1-47 行）与 `AgentPodManifest`（61-94 行）env 注入点。
- `server-go/cmd/server/main.go` — `sink.EnsurePodManifest` 闭包（约 132-171 行），唯一生产调用点。
- `server-go/internal/computer/orchestrator_test.go` — fakeKubectl 测试模式参考，新增测试放同文件。
- `server/k8s/claude-minimax-smoke.yaml`、`scripts/test-k8s-claude-minimax.sh` — 新增烟测两件套。

## Verification

前置：`kubectl config get-contexts` 含 `orbstack`；docker hub 可达（或先 `docker pull node:22-bookworm-slim`）。

1. `bash scripts/test-k8s-claude-minimax.sh` → 期望退出 0，日志尾部含 `claude --version` 版本行、claude JSON 输出（`result` 字段含中文答案）、`SMOKE_PASS`、`PASS`。这是新行为主证明（Pod 内 claude CLI → MiniMax 官方端点）。
2. 预检 curl 失败场景自查：脚本第 3 步的 HTTP 码非 200 时必须 fail-fast 并给出区域/模型 fallback 提示（可用错误 key 手跑一次确认路径，不必留在脚本里）。
3. `cd server-go && GOTOOLCHAIN=auto go vet ./... && go build ./... && go test ./internal/computer -count=1 -run 'TestAgentPodManifest' -v` → 新测试过、旧测试不回归。
4. 受管路径冒烟（不依赖 Part A）：`cd server-go && ANTHROPIC_BASE_URL=https://api.minimaxi.com/anthropic ANTHROPIC_AUTH_TOKEN=<key> ANTHROPIC_MODEL=minimax-m2.5 GOTOOLCHAIN=auto go test ./internal/computer -count=1 -run TestAgentPodManifestAnthropicEnv -v`，并检查 `AgentPodManifest` 输出（测试内已断言）。

## Assumptions & contingencies

- 模型字面量先 `minimax-m2.5`；若 API 返回 model not found，Pod 内自动用 `MiniMax-M2.5` 重试一次（已写死在 Pod args）。两者都失败 → 脚本打印完整日志退出 1，由用户决定是否换 M2/M3 字面量。
- 用户已选国内域 `api.minimaxi.com/anthropic`；若预检 404/域名不通，手动 `ANTHROPIC_BASE_URL=https://api.minimax.io/anthropic bash scripts/test-k8s-claude-minimax.sh` 切国际站重跑（脚本读同名 env 覆盖 Secret 值即可，实现上：脚本允许 `MINIMAX_BASE_URL` env 覆盖默认值）。
- OrbStack k8s 拉取 docker hub 的 `node:22-bookworm-slim`；若网络拉不动，先 `docker pull node:22-bookworm-slim`（OrbStack 的 k8s 与 Docker 共享镜像——unverified — confirm first；失败则临时把 manifest 的 command 改为先离线 `npm pack`，不在本计划展开）。
- npm 包名 `@anthropic-ai/claude-code` 为 Anthropic 官方 CLI 包名；装不上时脚本日志会直接暴露 npm 错误，属环境问题非代码问题。
- key 明文只出现在脚本参数与集群 Secret 中；脚本 stdout 一律掩码，不回显。
