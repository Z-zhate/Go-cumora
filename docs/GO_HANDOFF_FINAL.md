# Cumora 后端 Go 迁移 — Final Handoff（dev_go）

> 当前真实基线：`dev_go` @ `118ac00`（已推送 `origin/dev_go`）
> 对比基线：`main` @ `e919c74`（`origin/main`）
> 工作目录：`/home/cuczhangyi/workspace/go-cumora-dev_go`
> 审计日期：2026-08-20

## 1. 审计结论

本次直接对比了 `main...dev_go`、Node 后端 `server/src` 与 Go 后端 `server-go`：

- `main` 与 `dev_go` 的 `server/` 源码本体基本相同；Go 迁移代码位于新增的 `server-go/`，不是对 `server/` 的原地替换。
- `main...dev_go` 差异约 **200 个文件、38,474 行新增**，主要是 `server-go/`、`poc/` 和迁移文档。
- Node 后端当前约 **165 个 TS 文件、131,904 行**（包含测试与脚本统计口径）；Go 非测试代码约 **94 个 Go 文件、43,796 行**，Go 测试约 **81 个文件、22,878 行**。
- Go 侧已完成大量可运行的 REST、PG/Redis、文档、WS、runtime、BYOA 基础和 worker 代码；但 Go 文件规模与 Node 全量后端差距很大，**不能据此宣布 1:1 完整迁移**。
- 当前 `server-go` 的全量 `go test` 与 `go vet` 通过，只证明已实现代码通过当前测试，不证明 Node 全部行为已迁移。

## 2. 当前验证基线

在 `server-go/` 目录执行：

```bash
GOTOOLCHAIN=auto go test ./... -count=1
GOTOOLCHAIN=auto go vet ./...
```

结果：当前 12 个 Go 包通过，`go vet` 干净。集成测试使用真实：

- PostgreSQL：`192.168.10.241:5432`，`root/root`
- Redis：`192.168.10.241:6379`，密码 `redis6379`

工作树在本次审计时干净；本文件更新后会生成新的文档提交。

## 3. 已有 Go 实现

### 3.1 基础设施与数据

- Goose/原始 DDL 提取：`server-go/migrations/00001_schema.sql`
- PG：`pgxpool`、事务、`FOR UPDATE`、`SKIP LOCKED`、sequence counter
- Redis：seen 单调游标、hold token、claim、限流、compose anchor、worklog、thinking、wake pub/sub、busy heartbeat
- presence：多连接计数、0→1/1→0 状态翻转、启动时清理 stale human presence
- 当前目标仍是复用既有 61 张表，Go 侧不改 schema

### 3.2 REST 与 WebSocket

已有主要域：

- auth/me/preferences/logout/ws-ticket
- companies/projects/invitations
- conversations/messages/reactions/participants
- boards/columns/cards/comments
- documents
- calendar/events/dispatches/run-now
- polls/search/uploads/push
- admin/devtools/peek/convene
- shipping feature/release/friction/regression/readback
- inbound email HMAC、Message-ID 去重、线程化、落库、CH_MESSAGE_NEW
- 主 WS：ticket、hello、heartbeat、16 Redis 频道、背压骨架、文档 CRDT 帧、presence
- `cmd/documents`：独立文档 WS 对照服务

### 3.3 Agent 与 runtime

已有：

- reply 三闸门、seen/hold、monologue、fingerprint
- inbox、glance、status、memory、docs、cards、kanban、calendar、poll、claim、skills、DM、worklog 等部分 CLI 命令包
- scheduler、wake retry、busy、steer queue、turn-status、completion verification、agenda/stall nudge 部分能力
- `/runtime`：JWT、inbox、runs、llm-calls、wake-stream、CLI 核心分发、triage payload、status/typing、events、busy、thinking、worklog、notices、run heartbeat/finish 等
- Eino ResponsesModel 的适配与 mock 多跳工具调用测试

### 3.4 BYOA 与 worker

已有：

- Claude stream-json 持久会话适配
- Codex JSON-RPC app-server 基础适配
- BYOA daemon：SSE wake、debounce/coalesce、INBOX poll fallback、fake engine 闭环测试
- orchestrator：in-flight 去重、超时、FUSE 采样/准入/stuck 判定、Pod/PVC GC 函数
- workers：llm rollup、email retry、poll expiry、DB GC、email GC、trial sweep、stale-run、shipping maintenance 的部分 Run/Start 函数
- `cmd/server/main.go`：HTTP/WS/runtime、worker、presence reset、SIGTERM graceful shutdown 的启动骨架

## 4. 未实现或未达到 Node parity 的详细清单

### P0：核心行为仍未完整对齐

#### 4.1 `agents/cli.ts` 全量协议

Node 权威文件：`server/src/agents/cli.ts`，约 6,007 行。

Go 当前为多个独立命令包 + 部分统一分发，仍缺或未证明逐字 parity：

- 全部 CLI argv 解析规则和错误文案逐字对比
- card/kanban 全部子命令（cards add/move/assign/rename/comment/delete-comment/delete；kanban rename/columns/add-column/delete-column/delete）已覆盖
- email CLI whoami / inbox / show / contacts 已覆盖
- `doc image` 与 `doc image-delete` 已覆盖（含 absolute / anchored / anchor-miss / multi-anchor rejection / 跨公司租户隔离）
- `ApplyAgentEdit` 增 `append` / `prepend` 段落写入路径，供 anchored image 命中
- `cli reply --quote` / `-q` 已支持；同会话校验通过，跨会话拒绝（held 风格 ReplyResult）
- 仍缺：
  - 全部 CLI argv 解析规则和错误文案逐字对比
  - image generation 真实 provider（当前是明确错误/未配置路径）
  - attachment 的所有真实存储形态与 URL 重签
  - email CLI 全参数与 Resend 失败状态
  - claim/skills/calendar/poll 的所有边界和组合参数
  - Node/Go 同一输入的逐字输出、exit code、sideEffects 对比

当前 Go 测试证明若干核心命令可用，不等价于 6,007 行 CLI 全量迁移。

#### 4.2 Agent turn / Eino 深度 parity

Node 权威文件：`turn.ts` 约 3,516 行，另有 `turn-compaction.ts`、`turn-stream.ts`、`tools.ts`、`tools-shared.ts`。

Go 当前已有自写 hop loop 和 Eino ResponsesModel adapter，但仍缺：

- Eino ADK `TurnLoop`/`ChatModelAgent` 的正式生产装配（已落地 TurnRunner 流式路径：`OnStreamDelta` 增量回调 + `streamTurn` 聚合；ToolAware 优先于 Stream 的显式 dispatch 顺序，native function_call 驱动多 hop tool loop）
- 75% soft / 95% hard context compaction 的完整摘要与回灌（`compressPrompt` 两阶段截断已实现；完整摘要回灌仍缺）
- OpenAI/Anthropic/Codex usage 字段的全量映射与真实模型双跑
- image URL 失败后的剥图重试
- 模型策略：real-task 才能用大模型、违规降级、告警
- provider 429/5xx/timeout 的分类、retry、failover（已实现 `ClassifyError` 与 `TurnWithOptions` 重试路径：transient → retry、auth/quota → failover、其它 → fatal；仍缺真实 provider 流量的验证矩阵）
- steer 在 active tool batch 内的 AbortController 等价行为
- semantic completion reject 后真正继续回合，而非仅写 summary
- 真实 API key/真实模型流量验证；目前主要证据是 mock Responses server

##### EinoTurnModel.Stream 已就绪

`internal/agent/einomodel.go` 的 `EinoTurnModel.Stream(ctx, history)` 把 `agenticopenai.ResponsesModel.Stream` 包装成 `<-chan StreamChunk{Text, Done, Err}`；通道保证最终关闭（非 nil 帧 / EOF / 错误三种路径都正常传播），适配器对 `schema.AgenticMessage` 做增量文本提取。`TestEinoTurnModelStreamErrorsPropagate` 验证了 channel 永远不会因为 SSE 解析失败而挂死。

#### 4.3 BYOA daemon / engine / orchestrator 深度 parity

Node 权威文件：

- `server/src/agents/computer/daemon.ts`：约 2,601 行
- `server/src/agents/computer/engine.ts`：约 1,534 行
- `server/src/agents/runtime/orchestrator.ts`：约 1,257 行

Go 已有可运行基础，但仍缺：

- Claude/Codex 引擎完整选项、日志旋转、子进程树 SIGTERM→SIGKILL、超时恢复
- Codex/Claude 真机 provider 会话及 resume 兼容性验证
- daemon 本地 triage 的完整小模型判断；当前有简化的非空 inbox 路径
- 同回合 steering 完整合并到 engine session

##### Daemon 状态机已就绪

`internal/computer/daemon.go` 的 `BYOADaemon` 已带完整可观测状态机：`starting → attaching → listening → turning → polling / backoff → stopped`，线程安全 `State()` / `Stats()` 供 tray UI 读取。engine session 跨 turn 复用（持久 stream-json 会话），失败 turn 拆除会话下次冷启；连续失败爬 backoff 阶梯（5s→10s→20s→40s→80s 封顶），成功重置。`TestBYOADaemonStateMachine` 断言全生命周期转换。

##### FUSE + agenda 已就绪

- `fs-endpoints.ts` 全量 endpoints：`/runtime/fs/{list,read,write,unlink,stat}` 已落地（safeFsPath + WorkspaceListDir + WorkspaceStat + WorkspaceRead/Write/Delete 全部 wire 接通）
- agenda 全收集 + 分类：cards (assigned-or-mentioned in non-Done cols) + events (lookbehind/lookahead window) + stalls 全源；`Decide(ctx, AgentAgenda) ActionableAgenda` 签名与 Node classifier 对齐；`ClassifyAndFilter` fail-open 路径与 agenda.ts:319 的 promise.all() 行为一致

##### ExecKubectlRunner 已就绪

`internal/computer/orchestrator.go` 的 `ExecKubectlRunner` 是 KubectlRunner 的生产实现（`os/exec` 走 `kubectl` 二进制）；`baseArgs()` 注入 `--kubeconfig` / `--context` / `-n` 标志，Apply 通过 stdin 喂 manifest，Delete / ListPods 直接走 args。`run()` 把 cmd 重绑到超时上下文并把 stderr 拼进 error。`TestExecKubectlRunner{Apply,Delete,MissingBinary}` 用 shell stub 验证 argv + stdin 传递。

#### 4.4 RuntimeClient 与 `/runtime` 细节

Node runtime 目录约 18 个文件，总体约 2,000+ 行。

##### AgentRuntimeClient 已就绪

`internal/runtime/client.go` 的 `AgentRuntimeClient` 接口与 Node `client.ts` shape-for-shape 对齐（24 方法：persona/inbox/memory/context/climate/skills/faces/system prompt/status/typing/thinking claim/worklog dedup/human-active/run lifecycle/system notice/busy heartbeat），`InProcRuntimeClient` 提供进程内实现（真实 PG + Redis 直连，thinking claim 走 ZAddNX、worklog 走 SetNX+GetDel、busy 走 SET EX）。`TestInProcRuntimeClientLifecycle` 全方法面覆盖。HTTP 客户端实现仍缺（BYOA pod 远程模式）。

仍缺：

- persona、climate、skills、faces、roster 的完整 prompt 形状
- agenda 的 cerebellum 分类已对齐 Decide 签名；真实小模型分类器接线仍缺
- `/runtime/cli` 全量 CLI 子命令，不只是已接通的核心子集
- HttpRuntimeClient（远程 BYOA pod 模式）

### P1：生产 provider 与运维深度

#### 4.5 邮件与推送 provider

Node 文件：`email.ts` 约 1,028 行、`push.ts`、`fcm.ts`、`apple.ts`。

Go 已有抽象和 mock，但仍缺生产级：

- Resend 真 API client 的完整 headers、附件、错误码、retry/backoff 线上验证
- APNs JWT/provider token 真实发送
- FCM OAuth/service-account 真实发送
- Web Push VAPID 真实发送
- provider 失败后的 disabled device、重试、metrics、告警 parity
- attachment 对象存储 GC 与 provider resend 的完整组合路径

#### 4.6 OAuth 与账户/邀请边界

Go 已有 Google/GitHub state/code/profile/session 基础流程，但仍需：

- 真实 Google/GitHub credentials 回调验证
- redirect URI 多环境配置与 allowlist
- waitlist、邀请 token、OAuth 新用户 workspace 创建的完整组合
- Apple native Sign in with Apple JWT/client-secret/nonce 验证（当前仍为明确未配置路径）
- suspended/deleted/waitlist/duplicate identity 全错误矩阵

#### 4.7 Storage / OG / image

- R2 presign 已有 SigV4 代码与 mock 验证，但缺真实 R2 bucket 上传/回读/过期 URL 验证
- R2 refresh URL、附件公共 URL、对象 GC 组合路径仍需线上验证
- OG 已有受限 HTTP 抓取，但与 Node `og.ts` 的完整 OpenGraph/Twitter/image/redirect/SSRF 防护规则仍未逐项对比
- `avatar generation` 与 `generate-image` 仍没有真实图像 provider

#### 4.8 Shipping / admin 深度

- shipping 主 workflow/readback/maintenance 已有 Go 实现
- 仍需 production evidence/admiral 旁路的真实运行验证
- admin 全量 waitlist、suspend、audit、observability 与 Node `admin.ts` 逐字段 parity 未完成
- cost/rollup 仍需真实 provider usage 与账单数据对照

### P2：双跑、性能、切流尚未执行

#### 4.9 Node/Go 双跑

尚未形成自动化双跑 harness，仍缺：

- `chain` 场景
- `counting` 场景
- `werewolf` 场景
- `kanban` 场景
- 同一输入下 Node/Go 的消息序列、HELD、`llm_calls`、usage、purpose 自动 diff
- 真模型与 BYOA engine 双跑

当前已有的并发 0-dup 测试是 Go 内部验收等价物，不是 Node/Go 双跑。

#### 4.10 性能与容量

已有远程 PG 下的 REST P99 smoke，不是正式性能基线。仍缺：

- 本地/同地域 PG 的 wrk REST P50/P95/P99
- WS 长连接数量、2MiB/8MiB 背压、内存/GC、Redis fan-out 压测
- turn hop 延迟、Eino streaming throughput
- Node 与 Go 同硬件同数据的对照结果
- 数据库池大小、Redis pipeline、CPU/内存/网络 profiling

#### 4.11 灰度、影子流量与全量切流

`docs/CUTOVER_RUNBOOK.md` 已写入流程，但尚未执行：

1. Go 与 Node 同库同 Redis shadow
2. 内部公司按 `x-company-id` 灰度
3. 24–48 小时 observability 观察
4. 全量切流
5. Node standby 回退演练
6. 7 天稳定观察与 Node 退役

## 5. 不在迁移范围的内容

以下内容在 `GO_MIGRATION.md` 明确不迁移，不应计入后端未实现：

- 前端 `src/`
- Electron
- Capacitor / iOS / Android 壳
- Cloudflare Workers
- 已经是 Go 的 `agent-fuse`
- `public/` 静态资源与前端构建链

## 6. 规模与完成度说明

当前不能给出“按行数完成百分比”作为验收结论：Node 与 Go 的抽象边界不同，Go 一行可能替代多行 TS，也可能仍缺隐藏业务副作用。可靠结论是：

- **已具备**：数据库/Redis/主要 REST/文档协同/WS 基础、runtime 基础、BYOA 基础、worker 基础
- **未达到**：Node 全行为 1:1 parity、真实 provider 全覆盖、自动双跑、正式容量基线、生产灰度和全量切流
- **当前状态**：可作为内部 PoC/烟雾环境继续验证，不能据此 handoff 为“已完成生产替代 Node”。

## 7. 验证命令

```bash
cd /home/cuczhangyi/workspace/go-cumora-dev_go/server-go
GOTOOLCHAIN=auto go test ./... -count=1
GOTOOLCHAIN=auto go vet ./...
```

本次审计之后应再次确认 `git status --short` 为空，并将本文件单独 commit + push。
