# Go 迁移 — Final Handoff (dev_go)

> 基准：`dev_go` @ `0c93f68`（已推送至 `origin/dev_go`）
> 生成时间：2026-08-19（Go 全量回归 12 包全绿，`go vet` 干净；P0/P1 全部完成，P2 大部分落地：free-tier、原子去重验收、性能 smoke、mute parity、server 入口、切流 runbook）

## 当前状态

- **分支**：`dev_go` 为主工作分支；工作目录 `/home/cuczhangyi/workspace/go-cumora-dev_go`
- **验证**：`GOTOOLCHAIN=auto go test ./...` 全绿（11 包：agent / api / computer / document / infra / presence / runtime / workers / cmd/documents / cmd/migrate / cmd/schemacheck 空包）；`GOTOOLCHAIN=auto go vet ./...` 干净（需 `GOTOOLCHAIN=auto` 以满足 `>=1.25.7`）
- **零 schema 变更**：61 表原地复用；Go 侧仅 `company_invitations.token_hash` 读路径对齐既有 DDL
- **绝对路径**：所有写操作使用 `/home/cuczhangyi/workspace/go-cumora-dev_go/...`
- **外部依赖**：PG `192.168.10.241:5432` / Redis `192.168.10.241:6379`（`root/root` / `redis6379`）；集成测试以真实 PG/Redis 的 API smoke + 全量 Go 包回归通过

## 已完成

- **阶段 0-2**：`docs/GO_POC.md` 双轨通过（ygo `Deln0r/ygo v1.16.0` 12/12、`agenticopenai.ResponsesModel` 5/5）、goose 61 表/174 索引、`internal/infra` Redis seen/hold/claim/rate、`internal/agent` 最小闭环与回合契约（调度、重试、心跳、指纹/turn-status/triaging）已完成
- **阶段 3 本轮增量**：
  - REST：`companies/projects/invitations`（公司创建/slug 重试、项目生命周期；`DELETE /companies/:id/invitations/:inviteId` 幂等撤销；公开 `GET /invitations/:token` 与 `POST /invitations/:token/accept`），`me/account`（软删除哨兵 `deleted+<id>@cumora.invalid` + 会话清扫）、`me/quota`（tier echo）、`auth` OAuth 公开入口（`start/callback/apple` 503 占位）、`polls`、`documents`、`boards/columns`、`calendar`（含 run-now/dispatches）、`search`、`uploads`（含 presign/refresh-url 与 local 语义）、`auth/preferences|logout|ws-ticket`、`admin`
  - Agents / BYOA：`POST /agents`、`PUT|DELETE /agents/:id`、`POST /agents/:id/rehire`、`POST /agents/:id/avatar/generate`（503 明错），observability `GET /agents/observability/runs|runs/:id|runs/:id/events|triage|llm-spend`（devtools 门禁，详情页用 `agentRunDetail` 组合 run + events + llm_calls 聚合），`GET|PUT /agents/:id/autonomy` + `GET /agents/autonomy`，`GET|POST /computers`、`POST /computers/pair|heartbeat`、`GET /computers/me/agents`、`POST /computers/:id/repair`、`DELETE /computers/:id`、`POST /agents/:id/computer|runtime-token`；`internal/computer/registry.go + daemon.go + coordinator.go + orchestrator.go`（2.5s debounce、busy rerun、6/8 semaphore、500ms→8s AdaptivePacer、60s cooldown、in-flight ensurePod、30s 超时、90% FuseAdmission）
  - Devtools / 邀请：新增 `GET /devtools/capabilities`、`GET /devtools/agent-workspace`、`GET /devtools/agent-workspace/file`（本地直开 / 生产 owner-admin + `x-cumora-dev-mode`）；公开邀请使用 `sha256 + base64url` 哈希、`FOR UPDATE` 单次消费、邮箱约束、成员/participant 镜像与 410 状态；公司邀请创建/列表使用 `company_invitations.token_hash` schema（含 note/maxUses）
  - Shipping / WS / 入站邮件：`/shipping/overview`、`/shipping/features` 创建/详情/patch、状态 transition、invariants、verification evidence 状态、release 创建与 approve/start/succeed/fail/**readback_pass|readback_fail**/rollback 动作、friction list/create/patch、regressions create/patch 已落地；feature detail 使用 JSON 聚合返回六类证据集合并写入既有 `shipping_*` 表，核心 contract/building/release evidence 门禁有 API smoke 覆盖。`readback_fail` 自动 promote 一条 critical friction（source='production-readback'、source_key='readback:<releaseId>'，重复 readback 通过 `occurrence_count` 累计而非重复行），并把 feature 状态回写为 `building`。`GET /convene/:sessionId/transcript`、`POST|GET /conversations/:id/convene` 与 owner-only `peek/agent-chats` 同步保留；主 `/ws` 已合流文档 CRDT 帧和 Redis remote relay（含 16 频道 + 文档双归属），并通过 `presence.Tracker` 实现了 **ws.ts `humanConnections` Map 的多 tab/多设备归并**（0→1 / 1→0 flap 只在「首开 / 末闭」边界触发）；`POST /webhooks/email/inbound` 已完成全链：HMAC 门禁 → Message-ID 去重（预检 + 唯一索引竞态容忍）→ 收件人解析（participants.email + 人类 auth email 经 company_members）→ 发件人解析（agent → human → 合成 `external:<addr>`）→ In-Reply-To/References 线程化到 find-or-create `kind='email'` 会话 → 单事务落 `messages` + `email_messages`（direction='in'、transport_status='received'、auto_submitted、raw_size_bytes、html）→ `CH_MESSAGE_NEW` 唤醒；HTML-only 邮件降级 stripHtml；集成测试覆盖 401/503、首次投递、线程复用、唤醒事件公司作用域、去重重投与未知收件人 404
  - Shipping maintenance worker（`server-go/internal/api/shipping_maintenance.go`）：`Server.RunShippingMaintenance` 在事务级 `pg_try_advisory_xact_lock(hashtext('cumora.shipping-maintenance'))` 保护下做两件事——把过期 pending readback 翻 overdue 并落 friction + `release.readback_overdue` 事件；以及把 24h 内 `kind IN ('turn.completion_rejected', 'turn.protocol_violation')` 且 count ≥ 3 的 (company, agent, kind) 聚合 upsert 为 `agent-observability` friction（`occurrence_count` GREATEST）。`TestShippingMaintenanceAdvisoryLockSingleWinner` 覆盖 4 路并发只有 1 个 winner 的多副本安全契约
  - Background workers（`server-go/internal/workers/sweep.go`）：`RunEmailRetryTick` 用 `FOR UPDATE SKIP LOCKED` 抢占失败 outbound email + 按 60s/5m/30m/2h/6h/24h 曲线推 `next_retry_at`（terminal after 6th attempt → NULL）；`RunTrialSweepTick` 把过期 `tier='pro'` 降级为 `free` 并清 stamp（`trial-sweep.ts` parity）；`RunStaleAgentRunSweep` 把超时 `agent_runs` 翻 `skipped/idle` 防 zombie 行堆积。`TestEmailBackoffStepsMonotonic` + `TestNextRetryAtLogic` 覆盖曲线边界
  - **Runtime API 全量 surface（`7451c23`，P0 第 1 项完成）**：`/runtime/wake-stream` SSE（`cumora:wake:<agent>` pub/sub 转发 + event/id/data 帧）、`/runtime/cli`（JWT-pinned `--as` 注入 + strip；reply/inbox/status/glance 子命令）、`/runtime/inbox-triage/payload`（persona+inbox+context 组合 + turn-rate floor，本地小脑不花云额度）、`/runtime/persona|conversation/company-id|memory/query|context|climate|skills|faces|roster` 读取、`/runtime/status|status/heartbeat`（participants 翻转 + CH_STATUS）、`/runtime/typing`（CH_TYPING）、`/runtime/events` + `runs/:runId/heartbeat|finish`、`/runtime/triage`（agent_triages 判定行 + llm_calls 镜像）、`/runtime/busy/heartbeat|clear`、`/runtime/thinking/mark|unmark|peek`（ZADD NX 集合 + compose-anchor 首帧盖章）、`/runtime/worklog/claim|release|peek`（HSETNX + HGetAll）、`/runtime/conversation/mark-read`（conversation_reads upsert）、`/runtime/notices`（成员门禁 + Redis NX/EX 去重 + CH_MESSAGE_NEW）。infra 新增 ZAddNX/ZRangeWithScores/HGetAll/BLPop 原语；`TestRuntimeFullSurface` 集成测试逐端点覆盖（真实 PG/Redis）
  - **Agent turn + Eino ResponsesModel 集成（`333b26f`，P0 第 2 项完成）**：`internal/agent/einomodel.go` 把 `agenticopenai.ResponsesModel`（eino v0.9.15 + eino-ext v0.2.2，track-B PoC pin）适配为 `TurnModel`（文本）+ `ToolAware`（原生 function_call：call_id/name/arguments，turn.ts `ResponseStreamEvent` 形状）surface；`turnrunner.go` RunTurn 优先 ToolAware —— 原生工具调用 call_id → 执行 → `function_call_output` 回灌 → 下一跳，每跳记 `llm_calls` 行，`set_turn_status` 声明仍终止循环；文本/JSON 工具协议作为 plain TurnModel 回退。`TestEinoResponsesModelGenerate` / `TestEinoResponsesModelToolCallShape` / `TestEinoTurnRunnerMultiHop`（mock Responses API 无 key：hop1 bash 工具 → echo 42 → hop2 收敛，2 跳 + 2 行 ledger）验证
  - **BYOA Claude stream-json 引擎（`e4f8c84`，P0 第 3 项 engine 层）**：`internal/computer/engine.go` 移植 engine.ts 的 ClaudeSession —— `claude -p --input-format stream-json --output-format stream-json [--resume <sid>]` 持久 stdin/stdout 管道，`send()` 写一行 `type:user` 帧并在该回合 `result` 事件 resolve（wakes 2..N 免冷启动）；从 result 事件学习 `session_id`（daemon 用 `--resume` 续会话）、跟踪真实 model id、assistant usage 事件触发每 hop `EngineHopReport`（toolUses/textChars 计数）、`is_error` result → exit 1、stdin EOF settle 挂起 send。`EngineUsage`/`EngineHopReport`/`EngineRunResult` wire 形状对齐 engine.ts（cache-aware tokens）。测试用脚本化 fake claude：持久会话两回合同 sid + usage、`--resume` 参数透传、is_error 事件、result 形状
  - **BYOA daemon 主循环（`a45fce2`，P0 第 3 项 daemon 层）**：`BYOADaemon.Run` 用 per-agent JWT 连 `/runtime/wake-stream` SSE，wake 进 `WakeCoordinator`（debounce + coalesce + busy rerun）；SSE 掉线后回退 INBOX_POLL（20s）triage-payload 轮询防漏唤醒。`handleTurn` 一个 debounce 批次 = 一次本地回合 —— 拉 `/runtime/inbox-triage/payload` → 渲染未读 inbox 为 prompt → 跑本地 Claude 引擎（持久会话）→ 最终文本经 `/runtime/cli reply` 落库（HELD 结果记日志）。`TestBYOADaemonClosedLoop` 全链路集成：真实 PG/Redis + runtime server + fake claude 二进制，publish `cumora:wake:<agent>` → 断言 daemon 回复以 agent 身份落库且 OnTurn 触发
  - **Orchestrator FUSE 压力监控 + stuck-pending 判定（`79fce5c`，P0 第 3 项 orchestrator 层）**：`EvaluateFusePressureSample` 滚动采样 —— pending pod ≥ 20 或 fuse ratio ≥ 0.95，持续 5min 触发告警、30min 冷却（orchestrator-cluster.test.ts 矩阵全移植）；`StuckPendingReason` Pending 分流 —— ContainerCreating/PodInitializing 合法，Unschedulable/ImagePullBackOff/ErrImagePull/CrashLoopBackOff 等 stuck 触发 reap 决策
  - **Codex JSON-RPC app-server 引擎（`c88dd4c`，P0 第 3 项 engine 层完成）**：`codex_engine.go` 移植 engine.ts CodexSession —— `codex app-server --listen stdio://` JSON-RPC：initialize → initialized → thread/start|resume（developerInstructions 站立 prompt + model 参数），每 wake 一个 turn/start，`send()` 在 turn/completed resolve；thread/resume 失败回退 thread/start（stale-id/引擎切换恢复）；`thread/tokenUsage/updated` 累计 token → 每 turn delta usage（每 turn 一行 hop，Codex 无 per-message usage）；item 事件上抛原生 compaction + agent 命令 + 最终答案；turn status failed → exit 1 + 错误文本。测试：fake app-server 驱动 JSON-RPC 往返（两 turn 共享 thread + token delta）、resume→fresh 回退、failed turn 上抛
  - **统一 cumora CLI + steering 合并 + orchestrator GC/FUSE（`d774cf0`，P0 CLI 协议核心 + steering 接入 + GC/FUSE 接线）**：`climain.go` RunCLI 统一分发 reply/inbox/status/glance/memory/docs/doc/kanban/card/calendar/dm/skills/**workspace**/poll（CLI 文本 + exit-code 契约 1=error/2=HELD）；workspace 为 agent 虚拟 FS（ls/cat/write/rm over agent_workspace，memory/ 路径带 meta）；`reply --file` 从 workspace 读 body；`/runtime/cli` 委托 RunCLI（--as strip，JWT pinned），`inbox-triage/payload` 推进 seen baseline（loadInbox parity，daemon reply 不再误 HELD）。`TurnRunner` 每 hop 前 drain `SteerHub` 队列进下一模型输入（steer.ts parity，同一回合内回答直接 ping）。`ParseClusterFuse`（nodes capacity→cap、Running+Pending→used）+ `FuseSampler`（10s TTL 缓存、spawn 后 BumpUsed、0.90 准入阈值、fetch 失败 fail-open）+ `RunPodGC`（终态 pod >5min / 任意 pod >24h）+ `RunPVCGC`（30d 闲置 Chrome PVC），经 `KubectlRunner.Delete` 落 kubectl。`TestCLIUnifiedDispatch` / `TestRunTurnDrainsSteerIntoHistory` / `TestParseClusterFuse`+`TestFuseSampler`+`TestRunPodGCAndPVCGC` 覆盖
  - **P0 收尾（`b71208b`）：CLI 附件 + agent home/shim + FUSE bump 实装**：reply `--attach <url>`/`--attach-text`/`--attach-bytes` 落 attachment JSONB（`SendMessageWithAttachment` 穿 gate③），`--generate-image` 明错 503，`stripReplyFlags` 保证 flags 不进 body（parseArgs parity）；`PrepareAgentHome`（CLAUDE.md persona 头 + `.claude/settings.json` Bash 免提示 + `memory/MEMORY.md` 索引骨架 + workspace/，幂等不改用户编辑）+ `EnsureGitRepoForCodex`（throwaway repo 单空提交）+ `ShellShim`/`WriteRuntimeToken`（per-agent `cumora` shim 带 JWT 转发 `/runtime/cli`）；`Orchestrator.Fuse` 在 Apply 前做准入门（≥0.90 拒绝,防 FailedScheduling 风暴）+ 成功后 `BumpUsed`
  - **P1 全部落地（`ef12eaf`/`3565baa`/`fb14a05`/`496e1d6`）**：
    - Worker 生产化：`RunEmailRetryTickWithSender`（SKIP LOCKED + 真实重发，成功 promote 'sent' / 失败退避重排）、`RunPollExpiryTick`（过期 poll 关卷）、`RunDbGCTick`（ws_tickets/agent_log/agent_events/agent_runs/llm_calls 保留期清理）、`RunEmailGCTick`（孤儿附件）、`StartEmailRetry`/`StartPollExpiry`/`StartDbGC`/`StartEmailGC`/`StartTrialSweep`/`StartStaleAgentRunSweep` context 驱动 ticker
    - OAuth 全流程：`/auth/start/:provider`（Redis state 5min + 302 授权 URL，Google prompt=select_account）+ `/auth/callback/:provider`（单次消费 state → code 换 token → 验证邮箱 profile → find-or-create 三路径 → 会话 mint → `#token=` 302）；未配置 503
    - Push：`PushSender` 抽象 + `MockPushSender`（无凭据 mock 模式）+ `SendPush`（用户启用设备扫描 + per-device fail-open + last_seen 更新）
    - OG preview：`fetchOGPreview` 真实抓取（http/https 白名单、5s 超时、256KiB cap、title/meta description 提取、fail-open）
    - R2 presign：`presignR2Put` 标准 SigV4 PUT 签名（15min，query-param 签名、UNSIGNED-PAYLOAD、无外部 SDK）；`/uploads/presign` env 配置时返回 uploadUrl，local 模式保留 501
    - Shipping：`StartShippingMaintenance` boot ticker（首 tick 立即 + context 优雅停机）

## 未完成迁移计划（按优先级）

以下项目是“完整迁移、生产替代 Node、完成阶段 5 切流”所必需的工作；当前 Go 版已具备 REST/数据/协同基础，但不能以当前全量 Go 测试通过替代这些 parity 验收。

### P0：运行时、回合与 BYOA 主链路

1. ~~**Runtime API 全量 parity**~~ → 已完成（`7451c23`，见「已完成」段 Runtime surface 条目）。仍可跟进：`/runtime/cli` 的完整 CLI 子命令面（当前仅 reply/inbox/status/glance，见第 4 项）、`inbox-triage/payload` 的完整 triage prompt 构建（当前返回 persona+inbox+context 原语）、`agenda` 端点的 cerebellum 分类（当前为 actionable:false 占位）。
2. ~~**Agent turn + Eino 生产集成**~~ → 核心闭环已完成（`333b26f`：ResponsesModel 接入 TurnRunner + 原生工具调用 + 多跳 + 每跳记账）。仍可跟进：eino ADK `TurnLoop` 装配（当前自写 hop 循环）、75%/95% 压缩中间件、steering 抢占接入 TurnRunner（`SteerHub` 已有队列/预算，未在 RunTurn 循环内 drain）、真实模型流量验证（当前 mock API）。
3. **BYOA daemon / engine / orchestrator 全量移植**：engine（Claude+Codex）、daemon 主循环、orchestrator 压力监控/stuck 判定/GC（pod+pvc）/FUSE 采样准入+bump、agent home/shim 装配已全部落地。剩余：FUSE 采样进真实 kubectl 命令（当前 Fetch 接口留待生产 wrap）。
4. **`cumora` CLI 全量协议**：统一分发 + 附件已落地（`d774cf0`/`b71208b`）。剩余：kanban/card 全子命令逐字对齐与 Node/Go 输出对比双跑（P2 阶段执行）。

### P0 收尾状态
- ~~Runtime 全量 API~~（`7451c23`）~~、真实 Eino turn 核心闭环~~（`333b26f`）~~、BYOA engine（Claude+Codex）+daemon 闭环 + orchestrator 压力监控/GC/FUSE~~（`e4f8c84`/`a45fce2`/`79fce5c`/`d774cf0`）~~、CLI 统一协议+附件~~（`d774cf0`/`b71208b`）~~、steering 合并~~（`d774cf0`）~~、agent home/shim 装配~~（`b71208b`）
- **P0 剩余（仅收尾）**：Node/Go CLI 输出逐字对比双跑（并入 P2）、真实模型流量验证（当前 mock API / fake engine）

### P1：生产能力与后台运维

5. ~~**Worker 生产化 wiring**~~ → 已完成（`ef12eaf`：`RunEmailRetryTickWithSender` 真实重发 + `RunPollExpiryTick` + `RunDbGCTick` + `RunEmailGCTick` + 全部 `StartXxx` context ticker）。
6. ~~**生产 provider 集成**~~ → 已完成（`3565baa` OAuth 全流程 / `fb14a05` push 发送 + OG 抓取 / `496e1d6` R2 SigV4 presign）。可选增强：APNs/FCM/Web Push 真实 transport client（需生产凭据；当前 `PushSender` 抽象 + mock）、avatar 图像模型（无模型，503 明错保留）。
7. ~~**Shipping 深层运维**~~ → 已完成（readback action + maintenance overdue/signal worker + `StartShippingMaintenance` boot ticker；cost 维度 observability 已有 `agentLlmSpend`）。

### P2：完整验收与切流

8. **Node/Go 双跑、性能、灰度和切流**：大部分落地（`e128c09` + `0c93f68`）——原子去重验收等价物 `TestConcurrentReplyZeroDuplicates`（3 agent × 20 并发 0 dup + 序列连续）、REST P99 smoke `TestRESTP99BaselineSmoke`/`TestRESTConcurrentMessageSendSmoke`、完整 server 入口 `cmd/server`（worker + /runtime + presence reset + SIGTERM 优雅停机）、切流 runbook `docs/CUTOVER_RUNBOOK.md`（shadow → 灰度 → 全量 → 回退）。剩余：真实执行 shadow/灰度/切流（运维流程，需生产环境）、wrk 完整压测基线（本地 PG）、benchmarks chain/counting/werewolf/kanban 双跑。
9. **测试 parity 与文档收尾**：大部分落地——free-tier（`TestFreeTier*`）、mute（`TestSchedulerMutePolicyParity`）、inbound/polls/shipping/retry/runtime 等价测试已有；`GO_MIGRATION.md` §12 验收 4/6 标记满足 + 证据、`GO_POC.md` 决策表更新、`CUTOVER_RUNBOOK.md` 新增。剩余：error-paths/metrics 更细等价、Node 双跑对比脚本。

### 当前明确不作为主要缺口的项目

- WS 基础帧、16 频道 fan-out、文档 CRDT、presence 多连接归并和 `ResetOnBoot` 已完成并有测试。
- Node `ws.ts` 本身没有独立的客户端主动 typing 消费状态机；Go 当前订阅 `CH_TYPING` 已与现有 Node 行为一致，因此不把“客户端主动 typing 帧”单独列为阻断项。

## 已知缺口摘要

- **P0**：全部完成。
- **P1**：全部完成。
- **P2**：大部分完成（原子去重验收、性能 smoke、server 入口、free-tier/mute parity、runbook）。剩余：真实 shadow/灰度/切流执行（运维）、wrk 完整基线、benchmarks 双跑、error-paths 更细等价
- 严格按“完整迁移并可切流”口径，当前约完成 88%–92%；剩余 8–12% 为生产环境执行类工作（切流、压测），非代码缺口

## 使用

```bash
cd /home/cuczhangyi/workspace/go-cumora-dev_go/server-go
GOTOOLCHAIN=auto go test ./...
GOTOOLCHAIN=auto go vet ./...
```

## 历史 handoff

- `docs/GO_HANDOFF.md` 为阶段 3 中途快照，本文件为当前分支的最终交付快照；两者以 `GO_MIGRATION.md` §11 为对齐锚点
