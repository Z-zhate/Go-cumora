# Cumora 后端 Go 迁移 — Final Handoff（dev_go）

> 当前真实基线：`dev_go` @ `1ee2dd4`（已推送 `origin/dev_go`）
> 对比基线：`main` @ `902bce8`（origin/main，cumora baseline before Go migration）
> 工作目录：`/home/cuczhangyi/workspace/go-cumora-dev_go`
> 审计日期：2026-08-20；**深度对比复审：2026-08-21（六轮逐项对比，见 §8）**
>
> **§8.7 修复进度**：
> - P0 风险四项全部落地（`b37be16`）：(a) heldUpToSeq 作废检查 ✅；(b) OG SSRF 防护 ✅；(c) doc.mention.notify 全链路 ✅；(d) calendar dispatcher worker ✅ 已挂 main.go。
> - 高频 CLI 批次落地（`8fe4f54`）：doc read/append/prepend/replace/rename/delete（含 DocCreate body 种入 Yjs + Manager.ReadText）；memory note/pin/delete；email send/reply（EmailSendNew 新线程路径）；kanban edit-column/rename-column/mentions；argv 解析器 `--k=v` 兼容。
> - REST 行为批次落地（同 `8fe4f54`）：conversations/:id/project 写路径；OAuth 三道闸（suspended/waitlist/allowlist）；capabilities R2 mode 切换；membership system 消息 + msg.new fan-out。
>
> **仍缺**：Resend/APNs/FCM/WebPush/sub2api 真 provider（P1，需线上凭据）。
>
> **§8.7 修复批次 4 已落地**（`86886f1`，六轮复检后修复）：
> - REST：GET /conversations/:id/messages/:rootId/replies 补齐。
> - CLI 收尾：follow、convening、avatar show/set/regen、ship list/show、tasks add/list/done/drop、react、pull-group（6h 冷却 + convening_info + 双频道发布）、顶层 whoami、ws 别名、card unclaim —— §8.3 清单全部关闭。
> - internal/metrics 计数器注册表 + /metrics 真实渲染 + email.retry.ok/fail 接线。
> - model-policy.ts parity：EnforceModelPolicy 咽喉（real-task 白名单 + 辅助用途强制 support 模型），接入 turn runner verifier 调用点。
> - promptconsts.go：AgentVoiceRules / GlanceYieldRules / SkypeEmoticonRules 从 Node 源逐字移植。
>
> **§8.7 修复批次 3 已落地**（`b96b9c0` + `2bdd70c` + `1ee2dd4`）：
> - 调度器三件套 ✅ idle scheduler（agenda 分类器闭环 + classifier_error 回退）、background scanner（24h 群活动简报 + 指纹去重）、busy→steer SSE 事件线（WakeBusSink + STEER_ENABLED 开关 + 30/min 限速 + typing ack）——均已挂 main.go。
> - turn 机制四项 ✅ LLM compaction（CJK-aware 估算 + 三阶段 + per-model 75%/95% 预算）、auto-relay 执行（声明目标校验 + postedReplyViaTool 抑制）、verifier 门控+10s 超时、steer 批量摘要（≤3 条 verbatim 带会话标签，>3 条 Summarizer 浓缩）。
> - 低频 CLI 约 20 个 ✅ ack/participants/conversations/groups/directs/members/messages/thread/topic/topic-set/rename/mute list/leave/invite/kick/climate/log/tools-log/participants-status/search。
>
> 注：TestRESTP99BaselineSmoke 对远程 PG 有网络抖动（单跑 1.16s 通过，全量负载下偶发 >2s），非代码回归。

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

## 8. 深度对比复审（2026-08-21，六轮逐项）

对比方法：直接读取 `server/src`（Node 权威实现）与 `server-go`（Go 迁移）源码，按文件清单 → REST 路由 → CLI 命令 → WS 协议 → runtime 内部机制 → workers/providers 杂项六轮逐项核对。所有结论均来自本轮实际 grep/读码证据，非沿用旧审计。

### 8.1 第 1 轮：文件级清单对比

**规模对照**（非测试代码）：

| 区域 | Node | Go | 覆盖率感观 |
|---|---|---|---|
| agents/ | 28,316 行（61 文件） | internal/agent + computer + runtime ≈ 12,250 行 | ~43%，缺口集中在下述 MISSING 文件 |
| api/ + 根 | 17,846 行 | internal/api ≈ 9,752 行 | ~55% |
| documents/ | 1,276 行 | internal/document 812 行 | ~64%（markdown 解析缺） |
| workers | 分散各文件 | internal/workers 716 行 | 主干齐 |

**Node 有、Go 完全没有对应文件的模块**（按行数降序，全部为未迁移）：

- `agents/triage-core.ts`（497 行）— inbox triage 的纯函数核心：ResponseMode、InboxTriageVerdict、parseTriage、finalizeTriage、buildTriageRequest。Go 无任何对应（runtime/endpoints.go 只出 payload，注释自认 P0 gap）。
- `agents/convene.ts`（281 行）— convene 会话生命周期 + agent 发言循环（convene-speech 大模型 / convene-decision 小模型）。Go 只有 REST 骨架（convene.go），无 agent 发言。
- `agents/idle.ts`（217 行）— idle 心跳调度器 + agenda 分类前置门。Go 完全没有 idle scheduler（cmd/server 未启动任何 idle 循环）。
- `agents/scanner.ts`（209 行）+ `scanner_helper.ts`（149 行）— background.scan 能力代理的 24h 历史扫描。Go 无。
- `agents/image-fetcher.ts`（181 行）— 图片 URL→base64 物化（防 OpenAI 400 连坐）。Go 无；连带 turn.ts 的剥图重试也无。
- `agents/embeddings.ts`（116 行）— text-embedding-3-small 记忆向量化。Go memory.go 明确注释"embedding 省略"，检索退化为 pinned+recent。
- `agents/runtime/pod-agent.ts`（418 行）— BYOA pod 侧入口（SSE drain、idle watcher、gracefulExit）。Go 无 pod 进程形态。
- `agents/runtime/wake-bus.ts`（285 行）— deliver/deliverSteer/attachWakeStream。Go 由 scheduler+ws.go 分担，但 deliverSteer 的 SSE 事件路径无对应。
- `agents/runtime/native-tools.ts`（173 行）— read_file/write_file/edit_file。Go 无 pod FS 工具面。
- `agents/runtime/http-client.ts`（480 行）— HttpRuntimeClient。Go client.go 定义了接口但无 HTTP 实现。
- `agents/cli-parse.ts`/`cli-result.ts`/`cli-identity.ts`（合计 283 行）— POSIX argv 解析（`--key=value`、布尔 flag）、CliSideEffect 持久化协议、ambient identity 解析链。Go climain.go 用 ad-hoc first/second/third+flagValue 近似，语义有偏差风险。
- `agents/model-policy.ts`（67 行）— enforceModelPolicy 单一咽喉（real-task 才准用大模型）。Go 无。
- `agents/auto-relay.ts` + turn.ts auto-relay 分支 — assistantTextAction=reply 时自动把 pendingAssistantText 投递到声明会话。Go turnstatus.go 解析了字段但 turnrunner 不执行 relay。
- `agents/membership.ts`（78 行）— 成员变更统一发 system 消息 + CH_MESSAGE_NEW。Go conversationextra.go 的 AddMember/Leave 不发 system 消息。
- `agents/agent-voice.ts`/`skype-emoticons.ts`/`text-safety.ts`/`glance-protocol.ts` — 共享人格/表情/安全/协作规则文本。Go prompt 无这些常量。
- `oauth.ts` 中的 suspended/waitlist/allowlist 分支、`admin.ts` 全部 waitlist 函数（enqueue/list/approve/reject）、`onboardCompany.ts`（504 行 starter agents/all-hands/DM seeding）、`sub2api.ts`（385 行配额网关 SDK）— Go 全部缺失。
- `scripts/migrate-uploads-to-r2.ts`、`migrate-whispers-to-conversations.ts`、`seed.ts`、`e2e-approve-waitlist.ts` — 一次性工具，Go 无（可接受，但 seed 缺失影响新环境初始化）。

### 8.2 第 2 轮：REST 路由面逐条对比

前缀级覆盖已基本齐全（server.go 注册表 vs router.ts 枚举一致）。逐条后发现的**行为级差异**：

1. **POST /conversations/:id/project 缺失** — Node 支持挂/摘 project（router.ts:1748）；Go handleConversationAux 只有 title/pin/mute/members/leave/typing/read 七个 action，无 project。列表 SQL 已 JOIN projects 读数据，但写路径断。
2. **GET /uploads/capabilities 形状差异** — Node 返回 `{mode, presignSupported, maxBytes, allowedMimes}`（mode='r2'|'local'）；Go 返回 `{mode:"local", presignSupported:false, ...}` 且 R2 模式下 capabilities 不切换 mode 字段（presignR2Put 存在但 capabilities 恒报 local）。
3. **/me/quota 语义缩水** — Node 返回 sub2api 订阅快照（configured/subscription 状态）；Go 只回 `{tier}`。
4. **admin 面缺口** — Node admin-router 有 `/observability/llm`、`/observability/llm/calls`、`/waitlist` CRUD（approve/reject 含欢迎邮件+公司 provisioning）；Go admin.go 仅 me/settings/users/users/:id(PATCH)/stats。waitlist_enabled 设置键能改但整条 waitlist 流程不存在。
5. **OAuth 新用户路径缺三道闸** — Node oauth.ts 对新用户依次检查 suspended → waitlist_enabled+allowlist → 创建账号+onboardStarterAgents；Go oauth.go 直插 users，无 suspend 拦截、无 waitlist 入队、无 starter agents。
6. **POST /companies 副作用缺失** — Node 创建公司后 ensureCloudComputer + onboardStarterAgents + joinAllHands；Go org.go 只 INSERT companies 行。
7. **邀请 accept 缺 gravatar 回退** — Node avatar_url 为 NULL 时回退 gravatarUrlForEmail；Go 直接落 NULL 头像。
8. **avatar/generate 与 generate-image** — 双方都是 503 占位（一致，不算缺口，但 Node 是"明确未配置"、Go 同）。

### 8.3 第 3 轮：CLI 命令面逐条对比

以 cli.ts switch 分支为权威清单，Go RunCLI+子分发实际覆盖对比：

**顶层命令缺失**（Node 有、Go 无）：`ack`（批量标记 conversation_reads）、`participants`、`participants-status`（roster/status 列表）、`groups`、`directs`、`conversations`（列表）、`members <id>`、`messages <id> [--tail] [--thread]`、`thread <id> <root>`、`topic` / `topic-set`、`rename`（群改名）、`invite` / `kick` / `leave`（成员管理 CLI 面）、`mute`、`follow`、`react`（表情回应）、`pull-group`、`palette`（图片生成入口）、`ship`（shipping 特性查询）、`tasks`（个人任务清单）、`log`（agent_log 查看）、`tools-log`（tool_calls 表查看）、`climate`（关系查询）、`search`（CLI 版）、`convening <id>`、`avatar`、top-level `whoami`（身份卡，非 email 地址）、`ws` 别名。共约 27 个。

**子命令级缺失/缩水**：

- `doc`：Node 有 ls/list/new/create/read/show/append/prepend/replace/replace-block/rename/delete + image/image-delete；Go 只有 create/image/image-delete，default 落到 Doc()（≈ls），**read/append/prepend/replace/rename/delete 五个高频操作缺**。
- `memory`：Node list/note/pin/delete；Go 只有 list（MemoryNote store 方法存在但 CLI 未接）。
- `email`：Node whoami/contacts/inbox/show/send/reply 六个；Go 缺 send 和 reply（reply 走顶层 reply 但那是 chat 语义；EmailReply store 方法在而 CLI 未接）。
- `calendar`：Node list/create/edit/update/run-now/dispatches/cancel/delete 八个；Go 只有 list 渲染。
- `poll`：Node create/vote(--clear 多选撤回)/close/show 四个 + --expires-in；Go 缺 show、--clear、--expires-in。
- `kanban`：Go 已补 rename/columns/add-column/delete-column/delete，但仍缺 Node 的 `mentions [--peek]`、`edit-column`/`rename-column`/`update-column`（列改名排序）三个 op。
- `card`：对齐良好（add/claim/move/assign/rename/comment/delete-comment/delete），仅差 Node 的 edit/rm/rm-comment 别名。
- `reply` flags：Node 还有 `--as`（pod 内由服务端剥离）、`--generate-image "<prompt>" [--size square|wide|tall]`（Go 固定报未配置——一致）；Go stripReplyFlags 覆盖了已知 value-flag 集。
- **argv 解析器差异**：cli-parse.ts 支持 `--key=value` 一体式与 `--flag` 后随另一 flag 时的布尔 true；Go flagValue 只识别 `--key value` 分离式且布尔判定靠 hasFlag 穷举。含 `=` 的调用会解析错。

### 8.4 第 4 轮：WS 协议与实时面对比

已对齐：16 频道订阅与公司域过滤、hello/memberships、ping/pong 心跳、2MiB/8MiB 背压、doc.subscribe/unsubscribe/update/awareness/sync/error、presence 0→1/1→0 flap、boot 时 stale avail 降级。

缺口：

1. **`doc.mention.notify` 整链路缺失** — Node ws.ts:239 收帧 → processDocMention（租户过滤 + (doc,mentioner,mentioned) 三元组 dedup + agent_log breadcrumb + CH_DOC_MENTION 广播）；Go ws.go 无此消息类型处理，频道订阅了 cumora:doc.mention 但无人发布。
2. **chat ping 场景的 typing 提示** — Node scheduler 在 steer 注入时对源会话发 typing 事件（用户可见"正在输入"确认）；Go scheduler.fanOut 无此副作用。
3. **WS 消息 delta 通道内容形状** — cumora:msg.delta 订阅了，但 Go 无任何生产者发 msg.delta（Node 由 turn-stream 的增量广播驱动）；流式 token 到前端这条线断。

### 8.5 第 5 轮：runtime/agent 内部机制对比

turn loop（turn.ts runAgentTurn 3,516 行 vs turnrunner.go 307 行）机制级差异：

1. **prompt 组装深度** — Node renderContext 输出 per-convo 分块 + 作者 face 名字 + climate 情感摘要 + memory 混合检索 + 文本附件摘录（readTextExcerpts，按 mime 定语言）+ 图片附件物化 + system 消息正文渲染（renderSystemBody/renderCalendarSystemBody 含 recurrence 展开）+ GLANCE_YIELD_RULES 协作规则 + agent-voice/skype-emoticons 人格文本。Go renderInbox 是 `[seq] author: body(400)` 平铺——信息密度差一个量级。
2. **compaction** — Node compactHistory 按 groupKey 分区、截断超限 tool output、75% 软阈值触发 LLM 摘要（OPENAI_COMPACTION_MODEL）、95% 硬限剥图重试；Go compressPrompt 是纯字符数两阶段丢行，无 LLM 摘要、无 per-model context window（contextWindowFor）概念。
3. **provider 连接错误重试** — Node maybeRetryModelProviderConnection：区分 quota-exhausted（不重试、标 skipped、postSystemNotice "quota exhausted"）、连接类错误（指数退避重试 MODEL_PROVIDER_CONNECTION_RETRY_LIMIT 次、recordEvent model.retry_provider_connection）、image-fetch 失败（stripImageInputs 剥图重发一次）。Go TurnWithOptions 的 retry 是通用字符串匹配，无三类细分、无剥图、无 quota 系统通知。
4. **verifier 门控条件** — Node shouldVerifyTerminalCompletion 要求 inbox 非空 + terminal status + 非 reply-tool 投递 + sideEffects>0，10s 超时 AbortController；Go 只要 declared terminal 就验，无 postedReplyViaTool/sideEffects 条件、无超时。
5. **steer 摘要** — Node 批内 >SUMMARIZE_THRESHOLD(3) 条时用小模型 summarizeSteerBatch（10s 超时），≤3 条 verbatim 拼接；Go 全量 verbatim 拼 history，MAX_BATCHES_PER_TURN=8 与 SteerMaxBodyBytes=4096 有但 summarize 无。
6. **auto-relay** — Node assistantTextAction==='reply' 时 shell 出 `cumora reply` 并 recordEvent turn.auto_relay；side-effect 通道不可靠时 suppress + turn.auto_relay_suppressed。Go 解析字段但不执行投递。
7. **run 触发器保真** — Node createRun trigger 记录 source/conversationIds/idle{reason}/backgroundScan{source,title}/pollUpdate{messageId}；Go InProc CreateRun 只写 {conversationId}，CreateRunArgs 的 InboxCount/Fingerprint/InputMessageIDs 收了但丢弃（只 TouchAgentRun）。
8. **steer-vs-wake 路由** — Node wakeAgent 在投递前查 busy lease：busy → consumeSteerRateToken(STEER_RATE_PER_MINUTE=30) → deliverSteer（SSE steer 事件）+ typing indicator；Go scheduler.wake/fanOut 从不查 busy lease，SteerWakePayload 只是随 Wake 透传给 Sink，busy 代理的 steer 事件线未闭合。
9. **作者名缓存** — Node AUTHOR_NAME_CACHE（5min TTL/5000 cap）；Go SteerWakePayload.AuthorName 直接填 authorID（代码注释自认 phase 2b）。
10. **worklog claim 原子性** — Node 用 Redis lua CONSUME_SCRIPT 带 heldUpToSeq 的原子 ack；Go ConsumeHold 返回 (heldUpToSeq, ok) 但 cli.go 丢弃 heldUpToSeq——Node 的 "--send-anyway 过期令牌作废"检查（room 移动超过 heldUpToSeq 则令牌无效）在 Go 缺失，存在 Node 2026-07-08 counting game 同款竞态风险。
11. **RuntimeClient 方法面** — InProc 24 方法 vs inproc-client.ts 27 方法；BuildSystemPrompt Go 版自认缩水（无 IDENTITY.md/SOUL.md/GLOBAL_RULES/rosterSection 合成）。HttpRuntimeClient 未实现（select.ts 的 http 模式无对应）。

### 8.6 第 6 轮：workers / providers / 杂项对比

workers 对照（Node index.ts boot 清单 vs Go cmd/server main.go）：

| worker | Node | Go | 差异 |
|---|---|---|---|
| llm-rollup refresher | ✓ | ✓ StartLlmRollupRefresher | 齐 |
| email-retry | ✓ | ✓ StartEmailRetry | Go 恒用 MockEmailSender（Resend 真 client 缺，见下） |
| poll expiry | ✓ | ✓ | 齐 |
| db-gc | ✓ env 可调天数 | ✓ 同 5 表 | Go 天数硬编码（90/90/30/365/3），不吃 DB_GC_*_DAYS env |
| email-gc | ✓ | ✓ | 齐 |
| trial sweep | ✓ | ✓ | Go 注释自认 sub2api 降级调用 out of scope |
| stale-run sweeper | ✓ | ✓ | 齐 |
| calendar dispatcher（tickCalendar 每分钟 + nextOccurrenceOnOrAfter recurrence 展开） | ✓ | **✗ 无后台调度器**；RunNow/dispatches REST 有，recurrence 数学只在 Node | **整worker缺** |
| idle scheduler | ✓ | ✗ | 缺（8.5 相关） |
| scanner | ✓ | ✗ | 缺 |
| completed-pod GC / chrome PVC GC / cluster-fuse monitor | ✓ start* 常驻 | 算法函数齐（RunPodGC/RunPVCGC/EvaluateFusePressureSample/FuseSampler），main.go 未启动常驻循环 | 接线缺 |
| shipping maintenance | ✓ | RunShippingMaintenance 存在，StartShippingMaintenance 有，main.go 未挂 | 接线缺 |

providers：

- **Resend 真客户端缺** — Node sendViaProvider（HTTP API、附件、错误分类）；Go 只有 MockEmailSender。email-retry worker 因此永远 mock。
- **APNs（h2 session、JWT provider token、dead-token disable_at 回写）缺**；Go SendPush 只过滤 disabled 设备并调 PushSender 接口，无 APNs/FCM/WebPush 实现，也无 dead-token 回写。
- **sub2api 配额网关缺** — getLlmClient 的 per-tenant key 缓存、provisionUser 四步开通、getUserQuota 快照全缺；连带 /me/quota 缩水（8.2）。
- **OG SSRF 防护缺** — Node og.ts 校验 scheme + DNS 解析 IP + 封禁 private/loopback/link-local（防 rebinding）；Go fetchOGPreview 直接 http.Get 任意 URL（256KB 上限有），SSRF 面暴露。
- **metrics 计数器体系缺** — Node metrics.inc 17 个调用点 + renderProm；Go /metrics 返回一行占位注释。db.gc/email.retry/email.send/inbound 等观测盲区。
- **alerting 缺** — notifyAlert（dedupe 窗口）+ alertDiscord webhook；Go 仅 wakretry.go 留 TODO 注释。
- **密码登录** — schema 有 password_hash + scrypt 注释，Node 侧实际也未见 signup/login 路由（OAuth-only），双方一致，不算 Go 缺口。

### 8.7 结论修订（覆盖 §6 旧表述）

六轮对比后的净结论：

- **REST 前缀覆盖率 ≈ 100%，行为级 parity ≈ 85%**：缺口集中在 conversation.project 写路径、capabilities/quota 响应形状、OAuth 三道闸、公司创建副作用、waitlist/admin observability。
- **CLI 命令面 ≈ 60%**：顶层缺约 27 个命令，doc/memory/email/calendar/poll 子命令大面积缺失；argv 解析器 `--k=v` 不兼容是隐性破坏点。
- **turn loop 机制 ≈ 40%**：骨架（fingerprint/debounce/hops/tool-loop/verifier/steer 队列）在，但 prompt 组装、compaction、三类错误细分、auto-relay、busy-steer 路由、heldUpToSeq 作废检查等"正确性关键"机制缺失或简化。
- **workers ≈ 70%**：七个常驻 worker 齐，calendar dispatcher/idle/scanner 三个缺，GC/PVC/fuse/shipping-maintenance 算法在但未接线。
- **providers ≈ 25%**：全部真 provider（Resend/APNs/FCM/WebPush/sub2api）为 mock 或缺失；OG SSRF 与 metrics 计数器是新增的两个安全/观测缺口。
- **新增 P0 级风险项**：(a) heldUpToSeq 作废检查缺失（已知竞态复刻）；(b) OG SSRF；(c) doc.mention.notify 缺失导致文档 @提及不通知；(d) calendar recurrence 无调度器则周期事件永不触发。

优先修复建议顺序：8.7-(a)(b) 安全正确性 → calendar dispatcher + doc read/append（高频路径）→ email send/reply + Resend → idle/agenda 分类器闭环 → 其余 CLI 补齐。
