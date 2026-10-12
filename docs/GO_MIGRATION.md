# Cumora 后端 Go 迁移方案(详细版)

> 状态:调研完成,待 PoC 验证
> 日期:2026-08-19
> 范围:仅后端(`server/`);前端(`src/`)、Electron、Capacitor、Cloudflare Workers、`agent-fuse`(已是 Go)不在迁移范围
> 依据:本次对 `server/src/`、`docs/`、CI 配置、依赖生态的逐项代码核查;所有 SQL/Redis key/模块清单均来自源码证据
> 修订(2026-08-19 二次核查):修正 §6.1 三闸门豁免语义(2 人 DM 豁免为真)、Redis 频道清单(16 个)、表数(61)、后端 LOC(~66K 行)与工期(4-6 月);§5.2 新增 eino-ext 官方 Responses API 实现发现(`agenticopenai.ResponsesModel`)

---

## 1. 执行摘要

- **技术可行性:高**。Cumora 后端的难点(事务原子去重、Redis 跨副本协调、并发背压、子进程管理)恰好是 Go 的强项;GoFrame 覆盖 Web 层无死角;Eino 与 `turn.ts` 的多跳循环高度同构;Yjs 文档协同已有官方收录的纯 Go 移植(`Deln0r/ygo` / `reearth/ygo`)。
- **Eino 的定位**:替代"模型调用 + 循环 + 工具"这一层(约占总代码量 15%,即 `turn.ts` + triage + 工具执行)。协调仲裁、原子去重、turn-status 协议、成本账本是产品业务逻辑,任何框架都不管,换 Go 后照写。
- **三大前置决策**:
  1. Yjs 协同 → 采用 `Deln0r/ygo` CRDT 引擎,先做 2-3 天 PoC(§7.2);失败则回退 Node 边车
  2. OpenAI 调用 → 优先采用 eino-ext 官方 `agenticopenai.ResponsesModel`(Responses API 已有实现,§5.2);自实现 `BaseChatModel` 仅作兜底;或切换 Chat Completions
  3. 工程量:后端实测 ~66K 行 TS(`server/src`,61 表 / 16 Redis 频道 / 37 单测 + 23 集成),全仓含前端 ~109K 行;单人 4-6 个月 → 走渐进式迁移(§12)
- **不变量**:`cumora` CLI 协议、sequence/原子去重语义、seen 游标协调、`llm_calls` 账本结构、前端 WS 帧协议——全部不变(§6)。前端与存量 Agent 无感知。

---

## 2. 现状架构深度盘点

### 2.1 技术栈全貌

| 层 | 技术 | 备注 |
|---|---|---|
| 前端 | React 18 + TS + Vite + Tailwind;Zustand、TipTap 3 + Yjs 13(协同文档)、react-virtuoso、framer-motion | 不动 |
| 多端壳 | Electron 33(托盘/通知/深链 OAuth)、Capacitor 8(iOS/Android)、PWA | 不动 |
| 后端 | Node.js(≥20)+ Express 5 + `ws` 8;`tsx` 运行;无状态多副本,`INSTANCE_ID` 区分 | 迁移对象 |
| 数据库 | PostgreSQL:pg 8.20 + Drizzle(仅 schema 声明);`db/migrate.ts` 116KB 幂等裸 SQL(advisory lock + IF NOT EXISTS) | 原样保留 |
| Redis | ioredis 5.10:pub/sub 唤醒总线、presence、claim、限流、seen 游标(Lua)、hold token(Lua) | 逻辑原样 |
| AI 调用 | openai SDK 6.37(Responses API);BYOA:本地 claude/codex CLI | 见 §6 |
| 对象存储 | 本地磁盘(dev)/ R2(prod),AWS SDK v3 签名 URL | 换 Go SDK |
| 基础设施 | GKE + kubectl(server 壳进程调 kubectl 编排 agent pod)、Cloudflare Workers、Resend、APNs/FCM、PostHog | 运维面不变 |

### 2.2 服务端模块职责(逐模块)

| 模块 | 文件 | 规模 | 职责明细 |
|---|---|---|---|
| REST API | `api/router.ts` | 261KB / 6094 行 | 会话 CRUD、消息发送(事务+sequence)、reactions、参与人、计算机配对、看板、日历、文档、投票、上传(MIME 白名单)、搜索、OAuth 回调、邀请、tier 限制、sub2api 配额、devtools |
| Admin API | `api/admin-router.ts` | 19KB | 用户/公司管理、Observability 查询(llm_calls 汇总) |
| 出站邮件 webhook | `api/inbound-email.ts` | 19KB | Cloudflare worker → HMAC 校验 → 线程化落库 |
| Shipping 路由 | `api/shipping-router.ts` | 50KB | 产品发布生命周期(证据驱动) |
| WebSocket | `ws.ts` | 26KB | 消息/反应/typing/日历事件扇出、presence(avail/resting)、Yjs 文档帧转发、WS 背压(2MB 缓冲上限 / 8MB 断开) |
| 文档协同 | `documents/rooms.ts` | 33KB | Yjs Doc 内存管理、Redis CH_DOCS 跨副本扇出、document_updates 持久化、快照 |
| 唤醒调度 | `agents/scheduler.ts` | 39KB | CH_MESSAGE_NEW → claim 去重 → fanOutWake → triage → 云/BYOA 分流;唤醒重试、限流、静音、低优先级预算 |
| Triage 闸门 | `agents/inbox-triage.ts` + `agents/triage-core.ts` | 40KB | 硬判定(被@等)+ 小模型判定;合成唤醒闸门 |
| 回合循环 | `agents/turn.ts` | 166KB | 多跳工具循环(200 上限)、压缩(75%/95%)、turn-status 协议、语义完成验证、steering、busy 心跳、指纹幂等、图像剥离重试、每跳记账 |
| 世界动作 CLI | `agents/cli.ts` | 272KB | `cumora` 全部子命令:reply(三闸门)/ dm / memory / workspace / docs / card / kanban / calendar / email / poll / claim / skills / glance / inbox / status… |
| Steering | `agents/steer.ts` | 21KB | 回合中注入、工具中断(AbortController)、批处理/摘要 |
| 主动唤醒 | `agents/agenda.ts` | 28KB | 卡片/日历到期、stall nudge(claim + 冷却 + decline 封顶) |
| 运行时 API | `agents/runtime/*` | ~130KB | JWT 鉴权 /runtime:cli、inbox、wake-stream(SSE)、runs、triage payload、llm-calls;inproc-client(44.6KB)是 turn.ts 的 DB 通道(唯一直接 Redis 例外:notice-cap 计数器,§3.4) |
| Pod 编排 | `agents/runtime/orchestrator.ts` | 54KB | ensurePod(kubectl apply)、FUSE 准入控制(90% 拒绝)、PVC GC、已完成 pod GC、集群压力监控 |
| BYOA daemon | `agents/computer/daemon.ts` | 137KB | 配对、SSE 唤醒、防抖合并、本地 triage、引擎会话管理、AdaptivePacer、并发信号量 |
| 引擎适配 | `agents/computer/engine.ts` | 78KB | claude(stream-json 持久会话)/ codex(JSON-RPC app-server)适配 |
| 成本账本 | `agents/llm-ledger.ts` + `cost.ts` | 51KB | 每跳 llm_calls 行、rollup 预聚合、价格种子 |
| 记忆 | `agents/embeddings.ts` + 相关 | 5KB+ | text-embedding-3-small → pgvector(1536),缺失时降级 recency-only |
| 邮件 | `email.ts` + `email-retry.ts` + `email-gc.ts` | 59KB | Resend 出站、SKIP LOCKED 重试、附件 GC |
| 推送 | `push.ts` + `fcm.ts` + `apple.ts` | 27KB | APNs / FCM / Web Push |
| OAuth | `oauth.ts` | 32KB | Google/GitHub、state 校验、回调、邮箱验证 |
| 模型策略 | `agents/model-policy.ts` | 3KB | 大模型只准 real-task,违规降级 + P0 告警 |
| 后台 worker | 15+ 个 `start*` | 散 | idle 调度、scanner、邮件重试/GC、DB GC、trial sweep、日历调度、投票过期、llm rollup、shipping 维护、pod/PVC GC、run sweeper、computer 离线清扫 |

### 2.3 数据模型:61 张表(全部保留,Go 侧零 schema 变更)

**聊天核心**
`conversations`(kind: group/direct/whisper/email)、`messages`(sequence 单调)、`participants`(agent/human,computer_id/engine/model 列)、`conversation_counters`(**行锁序列源**)、`conversation_reads`、`conversation_mutes`(muted_until)、`message_reactions`

**Agent 运行时**
`agent_workspace`(虚拟 FS + embedding vector(1536)+ HNSW 索引)、`agent_memory`、`agent_log`、`agent_tasks`、`agent_climate`(affinity/trust 双极分)、`agent_runs`、`agent_events`、`agent_triages`、`agent_autonomy`、`tool_calls`、`llm_calls`(+`purpose` 枚举)、`llm_calls_rollup`(小时桶)、`convening_info`、`convene_sessions`、`convene_transcript`

**组织/用户**
`users`、`companies`(含 pair_token)、`company_members`(owner/admin/member)、`sessions`(token_hash)、`user_preferences`、`user_identities`(oauth)、`auth_attempts`、`audit_events`、`ws_tickets`、`email_verification_tokens`、`projects`、`company_invitations`、`app_settings`、`waitlist`

**产品功能**
`boards`、`board_columns`、`board_cards`、`board_card_comments`、`board_mention_reads`、`calendar_events`、`calendar_dispatches`、`calendar_reminders`、`poll_votes`、`documents`、`document_updates`(Yjs 增量)、`document_snapshots`、`document_mentions`

**邮件/推送/设备**
`email_messages`(smtp_message_id/in_reply_to/transport_status)、`email_attachments`、`email_contacts`、`push_devices`

**BYOA/发布**
`computers`(kind: cloud/local/vps,credential_hash,pair_token)、`shipping_features` / `shipping_invariants` / `shipping_verifications` / `shipping_releases` / `shipping_friction_reports` / `shipping_regressions` / `shipping_events`

### 2.4 Redis:频道与 key 命名空间(全部保留)

**pub/sub 频道(16 个,redis.ts 常量,全部保留)**:
- 消息/会话:`CH_MESSAGE_NEW`(`cumora:msg.new`)、`CH_MESSAGE_DELTA`(`cumora:msg.delta`)、`CH_CONVO_UPDATED`(`cumora:convo.updated`)、`CH_REACTIONS`(`cumora:reactions`)、`CH_TYPING`(`cumora:typing`)、`CH_GROUP_PULLED`(`cumora:group.pulled`)
- 唤醒/状态:`CH_STATUS`(`cumora:status`)、`CH_POLLS`(`cumora:polls`,scheduler 订阅做投票唤醒)、`CH_CONVENE`(`cumora:convene`)
- 看板/日历:`CH_BOARDS`(`cumora:boards`)、`CH_CALENDAR_EVENTS`(`cumora:calendar.events`)、`CH_CALENDAR_REMINDER`(`cumora:calendar.reminder`)
- 文档:`CH_DOCS`(`cumora:docs`)、`CH_DOC_UPDATE`(`cumora:doc.update`)、`CH_DOC_AWARENESS`(`cumora:doc.awareness`)、`CH_DOC_MENTION`(`cumora:doc.mention`)

**key 族**:
| 前缀 | 用途 | TTL |
|---|---|---|
| `cumora:seen:<agent>:<convo>` | seen 游标(Lua 单调不减) | 600s |
| `cumora:compose-anchor:<agent>:<convo>` | 回合开始时间戳(现仅存,不再闸门) | 600s |
| `cumora:held:<agent>:<scope>` | hold token(GET+DEL 原子消费) | 120s |
| `cumora:wake:<agent>` | SSE 唤醒通道 | — |
| `cumora:busy:<agent>` | busy 心跳(wake vs steer 分流) | 5s(2s 续) |
| `cumora:wake-retry:due` / `:jobs` | 唤醒重试队列 | — |
| `cumora:steer-rate:<agent>` | steer 限流 | 60s |
| `cumora:agent-turn-rate:<agent>` | 回合激活预算 | 60s |
| `cumora:lowpri-wake:<…>` | 低优先级唤醒预算(进程内 + Redis) | — |
| `cumora:poll-vote-wake-claim:<msg>` / `:poll-close-…` | 投票唤醒去重 | 8s / 600s |
| `cumora:nudge:<convo>` / `:nudge-declines:<convo>` | stall nudge claim / decline 计数 | — |
| `notice-cap:agent_turn_failed:<agent>:<convo>` | 失败通知封顶 | 3600s |
| `cumora:claim:*` / worklog | 工作单元认领 | 见 claim 语义 |

### 2.5 核心数据流(迁移必须复现的行为)

```
① 发送  用户/Agent POST → 事务{conversation_counters UPSERT 领 sequence → INSERT messages}
          → COMMIT → Redis publish CH_MESSAGE_NEW
② 唤醒  每副本订阅 → claim 去重(唯一执行者)→ 静音检查 → 预算检查
          → triage(硬判定/小模型)→ actionable?
③ 分流  云:ensurePod(kubectl,幂等 + FUSE 准入)→ pod 连 SSE wake-stream
         BYOA:Redis → SSE → 本地 daemon(防抖 2.5s → 本地 triage → 引擎会话)
④ 回合  runAgentTurn:loadPersona/Inbox → 指纹幂等 → createRun → markThinking
          → hop 循环(≤200):模型 → 工具(bash+cumora CLI)→ 回灌 → 压缩/steering
          → set_turn_status 语义收尾 → 完成验证
⑤ 记账  每跳 llm_calls 行;rollup 小时桶;triage 行
```

---

## 3. 目标架构设计

### 3.1 技术选型与理由

| 职责 | 选型 | 理由(证据) |
|---|---|---|
| Web 框架 | **GoFrame v2** | 路由/中间件/参数绑定/gerror/静态文件/SPA fallback 全覆盖;官方 WebSocket 支持(gorilla/websocket 封装,含 wss);`gf init` 脚手架 |
| ORM | GoFrame `gdb` | 原生 `Query/Exec/GetOne/GetAll` + 事务 API;裸 SQL(ON CONFLICT、SKIP LOCKED、FOR UPDATE、advisory lock、pgvector)直接执行;DO 对象约束 |
| Redis | go-redis v9 | 完整命令面 + Lua `Eval` + pub/sub |
| LLM 编排 | **Eino**(cloudwego/eino + eino-ext) | ChatModelAgent / TurnLoop / Summarization / Retry-Failover / callbacks |
| Yjs | **Deln0r/ygo** | 字节级 V1/V2 线兼容,官方 docs 收录(§7.1) |
| 迁移 | goose + .sql 文件 | migrate.ts 本质是幂等 SQL(advisory lock + IF NOT EXISTS),提取原样跑 |
| K8s | `exec.Command("kubectl")` 或 client-go | 现状就是 kubectl 壳进程;client-go 为可选演进 |
| 邮件 | `net/smtp` 不用;Resend 官方 Go SDK / `go-mail` | Resend 有 REST,直接 HTTP 调也可 |
| 推送 | `go-apns2`、`firebase-admin-go`、`webpush`(web-push-go) | 成熟 |
| OAuth | `golang.org/x/oauth2` | 标准 |
| 反向代理 | `net/http/httputil.ReverseProxy` | sub2api 网关,比 Node 更简单 |
| 限流 | `golang.org/x/time/rate` + 自写滑动窗口 | Redis INCR 语义现状保留 |

### 3.2 Go 项目目录骨架(遵循 GoFrame 惯例)

```
server-go/
├── go.mod / go.work
├── manifest/
│   ├── config/config.yaml          # database / redis / server 配置
│   └── docker/ + k8s/              # 镜像与清单(复用现有)
├── internal/
│   ├── cmd/                        # gf 入口
│   ├── api/                        # 路由定义(openapi 注解)
│   │   ├── chat/  admin/  runtime/  email/  oauth/  computer/
│   ├── dao/  do/  entity/          # 代码生成(禁止手改)
│   ├── service/                    # 业务逻辑(GoFrame 惯例,不用 logic/)
│   │   ├── message/  conversation/  participant/  board/  calendar/
│   │   ├── document/  poll/  shipping/  email/  push/  auth/
│   │   └── agent/
│   │       ├── scheduler/          # 唤醒调度 + 预算
│   │       ├── triage/             # 小模型闸门
│   │       ├── turn/               # 回合循环(Eino 集成点)
│   │       ├── cli/                # cumora 世界动作协议(原子去重)
│   │       ├── steer/  agenda/  memory/  climate/  personas/  skills/
│   │       ├── runtime/            # /runtime API + RuntimeClient 等价物
│   │       ├── orchestrator/       # kubectl pod 编排
│   │       └── computer/           # BYOA daemon + engine adapters
│   ├── ledger/                     # llm_calls 记账 + rollup
│   ├── infra/                      # pg 池、redis、JWT、storage 抽象
│   └── workers/                    # 全部后台 worker
└── test/                           # 集成测试(§9)
```

### 3.3 并发模型差异与适配要点

| 维度 | Node 现状 | Go 迁移 | 适配注意 |
|---|---|---|---|
| 每连接内存 | WS 客户端在单线程事件循环,背压靠字节数上限(2MB/8MB) | 每连接一个 goroutine,读写天然并发 | 保留背压语义:写缓冲上限 + 超限断开 |
| 并发池 | `WAKE_FANOUT_CONCURRENCY` 信号量保护 pg 池(20) | goroutine + channel 信号量 | 同样保留(可改 pgx 池大小) |
| 定时器 | 15+ 个 setInterval/unref | `time.Ticker` + `context` 取消 | worker 优雅停机用 context |
| 子进程 | spawn + 事件流(daemon 管理 claude/codex) | `os/exec` + bufio.Scanner 逐行解析 stream-json | 注意 SIGTERM 传播、进程树清理(现状 `SIGTERM→SIGKILL` 宽限逻辑) |
| 单实例内共享 | Map LRU(作者名缓存等) | `sync.Map` 或分片 LRU | 锁粒度注意热路径 |

### 3.4 RuntimeClient 接口等价物(关键抽象)

现状 `turn.ts` 的 DB 访问全部经 `AgentRuntimeClient`(inproc 实现 44.6KB,可换 HTTP);唯一直接 Redis 访问是失败通知封顶计数器 `redis.incr('notice-cap:agent_turn_failed:<agent>:<convo>')`(turn.ts:1742,TTL 3600)。**Go 侧保留此抽象**,收益:
- turn 逻辑可单元测试(注入 fake client)
- 未来 pod 内 turn 走 HTTP 变体只换实现

```go
type RuntimeClient interface {
    LoadPersona(ctx, agentID) (*Persona, error)
    LoadInbox(ctx, agentID) ([]InboxRow, error)
    LoadMemory(ctx, agentID, query string, limits MemoryLimits) ([]MemoryRow, error)
    LoadContext(ctx, agentID, convoIDs []string) ([]ContextRow, error)
    CreateRun(ctx, RunSpec) (string, error)
    MarkThinking(ctx, agentID string, convoIDs []string, ttl time.Duration) error
    RecordEvent(ctx, Event) error
    RecordBusyHeartbeat(ctx, agentID string, ttl time.Duration) error
    HeartbeatStatus(ctx, agentID, status string) error
    RecordLlmCall(ctx, LlmCall) error
    // …(对照 inproc-client.ts 全方法面)
}
```

---

## 4. 模块级迁移设计

> 难度:★ 简单(1-2 周)★★ 中等(2-4 周)★★★ 复杂(1-2 月)

### 4.1 数据层与迁移脚本 ★★
- `migrate.ts` 的 DDL 提取为 `migrations/*.sql`(goose 支持 SQL 文件)。
- **保留**:advisory lock 跨实例串行化(`pg_advisory_lock(7643178926104)`)、`lock_timeout=5s`、statement_timeout=0 豁免、CONCURRENTLY 索引构建在锁外、`CREATE EXTENSION IF NOT EXISTS vector` 尽力而为 + 优雅降级。
- pgx 池配置:现状池 20、`SKIP LOCKED` 重试语义、`FOR UPDATE` 事务隔离级别保持默认(READ COMMITTED)。

### 4.2 原子去重(sequence + verbatim-dup)★★
**语义不可动摇**(§7.1),Go 侧事务草图见 §13.1。要点:
- `conversation_counters` UPSERT 行锁 = 串行点,Go 的 `pgx.Tx` + 原生 SQL 原样表达
- 锁内重查 `author_id <> $1 AND kind='text' ORDER BY sequence DESC LIMIT 1` 逐字比对
- ROLLBACK 后 `recordSeen` + `recordHold`(Redis)语义不变

### 4.3 唤醒调度器 ★★
- Redis subscribe 每副本一个 goroutine;claim 用 `SET NX EX 60`(现状语义)
- 预算:`AGENT_TURN_RATE_PER_MINUTE=30` 用 Redis INCR+EXPIRE 原子实现(fail-open);低优先级 20/min/进程 用进程内计数
- fanOut 并发信号量保留
- 唤醒重试(`cumora:wake-retry:*`,60 次上限,指数退避)

### 4.4 turn 循环(最大单件)★★★
见 §6 Eino 集成。**协议层自写**:指纹幂等、turn-status、完成验证、busy 心跳、per-hop ledger。

### 4.5 cumora CLI 世界动作 ★★★
- 272KB 的全部子命令逐个移植为 Go 函数;输出文本格式与 exit code(1=error / 2=HELD)逐字对齐
- 原子去重、monologue 闸门(3+ 人 10min)、email 自动提升、`--generate-image`/`--attach-*` 附件三形态、引用解析——全部保留
- 工具注册走 `utils.InferTool`(自动 JSON Schema),但 CLI 文本协议不变

### 4.6 REST API ★★
- 按路由域拆分迁移(auth → chat → computer → board → calendar → doc → poll → email → shipping → admin)
- 鉴权:现状 Bearer + `x-company-id` 租户解析 + 角色门(owner/admin,OWNER_ONLY),GoFrame 中间件等价实现
- 上传 MIME 白名单(禁 html)、本地静态 `/uploads` 的 nosniff + attachment 处置、R2 直传签名——不变
- 错误响应形状 `{error: "..."}` 不变(前端 `api/client.ts` 依赖)

### 4.7 WebSocket ★★
- 帧协议(JSON envelope + Yjs 二进制帧)不变;`ws_tickets` 60s 一次性握手;presence 计数(多端合并,0→1 avail / 1→0 resting)
- 背压:2MB 停止发送 / 8MB 断开重连

### 4.8 文档协同(ygo)★★
见 §7.2。引擎替换为 ygo CRDT;帧协议、`document_updates`/`document_snapshots` 持久化、Redis CH_DOCS 扇出逻辑保留。

### 4.9 Pod 编排 ★★
- kubectl 壳进程:保留 retryable 错误分类、30s 超时、并发信号量(`KUBECTL_MAX_CONCURRENCY`)
- FUSE 准入:10s 缓存采样 + 0.90 阈值 + spawn 后内存 bump;`inFlight` 去重 + 180s watchdog
- GC:已完成 pod(60s)、Chrome PVC(30d 闲置)、集群压力监控(20 pending / 95% fuse,5min 持续告警)

### 4.10 BYOA daemon ★★★
- 状态机逐项对照 COORDINATION.md 防御层:防抖 2.5s、burst 合并成一次回合、同回合 steering、`INBOX_POLL_MS=20s` 兜底、大小脑信号量(6/8)、spawn ≥500ms + AdaptivePacer(翻倍封顶 8s)、429 冷却 60s 静默、per-agent 目录/JWT/shim
- 引擎适配:claude `-p --input-format stream-json --output-format stream-json --resume`;codex `app-server --listen stdio://`(JSON-RPC)
- 引擎日志上报 `/runtime/llm-calls` 进同一账本

### 4.11 邮件 / 推送 / OAuth ★★
- Resend REST(Go 直接 HTTP 或官方 SDK);SKIP LOCKED 重试 worker、附件 GC、`transport_status` 状态机
- 入站:HMAC(SHA256)校验 → 线程化(In-Reply-To/References)→ 落库 → CH_MESSAGE_NEW
- 推送:APNs(go-apns2)、FCM(firebase-admin)、Web Push(web-push-go);`push_devices` 语义保留

### 4.12 后台 worker 全家桶 ★★
15+ 个定时器统一为 `workers/` 包,`context` 驱动优雅停机;advisory-lock 选主(现状 llm rollup 已用)模式推广到所有跨副本 worker。

---

## 5. Eino 集成详细设计

### 5.1 turn.ts ↔ Eino 逐特性对照

| turn.ts 特性(证据位置) | Eino 对应物 | 匹配度 | 备注 |
|---|---|---|---|
| 多跳循环(hop ≤ 200,工具回灌)(turn.ts:2396) | `ChatModelAgent`(ReAct) | ★★★ | 循环骨架直接对应 |
| 工具定义手写 JSON Schema(tools-shared.ts) | `utils.InferTool` | ★★★ | 自动生成,但输出文本协议不变 |
| 模型连接重试/图像剥离重试(turn.ts maybeRetry*) | `ModelRetryConfig.ShouldRetry` | ★★★ | RetryContext 提供完整上下文 |
| steer 注入 + 工具中断(turn.ts registerActiveToolBatch) | `TurnLoop.Push(withPreempt(AfterToolCalls))` + `WithCancel` | ★★★ | 抢占安全点语义一致 |
| 上下文压缩(75% 阈值 LLM 摘要,turn.ts compactHistoryWithSummary) | Summarization middleware | ★★★ | 阈值策略可配 |
| per-hop 记账(turn.ts recordHop → llm_calls) | `callbacks.Handler` | ★★★ | 每跳回调记一行 |
| **turn-status 协议**(set_turn_status,沉默≠done) | 无 | — | **自写**:模型循环外再包一层状态机 |
| **语义完成验证**(verifyTerminalCompletion 小模型核查) | 无 | — | 自写:终态后调小模型校验,不通过打回继续 |
| **指纹幂等**(相同 inbox 不重跑) | 无 | — | 自写:run 开始前 Redis/内存比对 |
| **busy 心跳**(wake vs steer 分流) | 无 | — | 自写:Redis TTL 5s 续 2s |
| 模型选择策略(enforceModelPolicy) | 无 | — | 自写:调用点门控 + P0 告警 |
| 小模型 triage 判定(triage-core) | 无(直接用 ChatModel) | — | 纯业务,不依赖 agent 框架 |

### 5.2 OpenAI 调用桥接(Responses API)

现状:`client.responses.create({stream:true})`(主回合 turn.ts:2592,另有 1188/1337/1496 调用点),`ResponseStreamEvent` 流式,tool call 形状为 function_call items + call_id。

eino-ext 普通 `openai.ChatModel` 实现的是 **Chat Completions**(`/chat/completions`,已核实源码)。但 eino-ext 另有官方 Responses API 实现。两条路:

**路径 A(推荐):eino-ext 官方 `agenticopenai.ResponsesModel`**
- `cloudwego/eino-ext/components/model/agenticopenai` 已实现 `model.AgenticModel` 的 Responses API 版本:`NewResponsesModel`(基于 `openai-go/v3/responses` 包,responses_model.go),含流事件转换(`responses_event_convertor.go`)、工具调用、usage 解析
- eino ADK 的 ReAct agent(`adk/react.go`)经 `AddAgenticModelNode` 直接消费 `AgenticModel`——无需手写 `Generate/Stream/BindTools`
- 保持与现状完全相同的 Responses API wire 行为,零协议回归风险
- 工作量:PoC 阶段验证装配(与 TurnLoop 组合、回调节点挂账、重试/降级语义);仅当官方包覆盖不了(如自定义 usage 字段、特殊重试策略)才落回自实现 `BaseChatModel`(约 1-2 周)

**路径 B:切 Chat Completions**
- 现状已移除 `previous_response_id`(为兼容 sub2api 每次重发完整 transcript),与 chat completion 的 messages 数组几乎同构
- 但 tool call 形状、reasoning、流事件不同 → 需要回归全部 agent 行为
- 不推荐作为首选项,可作 A 的兜底

### 5.3 工具注册设计

```go
// 每个 cumora 子命令 = 一个 eino tool(经 bash 语义保留,或直接注册)
bashTool, _ := utils.InferTool("bash", "run a bash command as the agent", func(ctx context.Context, in *struct {
    Command string `json:"command" jsonschema_description:"bash -c command"`
}) (string, error) {
    return agentShell.Run(ctx, in.Command) // 内部:namespace + cumora CLI 协议
})

setStatusTool, _ := utils.InferTool("set_turn_status", "declare turn state", setTurnStatus)
```

**注意**:现状模型只暴露 `bash` + `set_turn_status` 两个原生工具(世界动作都从 bash 里调 cumora CLI)。Go 版保持同样表面(tool 面不变 = prompt 行为不变),`bash` 内部改为直接调 Go 的 CLI 函数而非子进程(可省进程开销,但输出格式必须一致)。

### 5.4 回调与账本

```go
type ledgerHandler struct{ store *ledger.Store }
func (h *ledgerHandler) OnStart(ctx context.Context, info *callbacks.RunInfo, input callbacks.CallbackInput) error
func (h *ledgerHandler) OnEnd(ctx context.Context, info *callbacks.RunInfo, output callbacks.CallbackOutput) error
// 内部:每次 model 调用写 llm_calls 行(purpose='agent-turn', hop, usage, latency, status)
```

`llm_calls` 表结构、`purpose` 枚举(`agent-turn / inbox-triage / completion-verify / compaction / steer-summary / convene-speech / convene-decision / agenda / palette / gender / synthetic-wake-gate / …`)、rollup 小时桶逻辑原样保留。

---

## 6. 业务契约(迁移不变量)

### 6.1 原子去重三闸门(核心正确性)

```
第①闸门(廉价,非原子):seen-cursor 预检
  读 Redis cumora:seen:<agent>:<convo>(Lua 单调,TTL 600s,展示即记录)
  有 sequence > baseline 的 peer 消息 → HELD(exit 2)+ 内联新消息 + recordSeen + recordHold
  --send-anyway 仅在有 hold token 时生效(消费前校验 heldUpToSeq 未过期;token 过期即失效)
  **豁免(与闸门②同块,cli.ts: preflightApplies = !monologueBypass && members.length > 2)**:
  2 人 DM;--continue / --also(monologueBypass)

第②闸门(快速短路):事务外 verbatim 预检(cli.ts VERBATIM-DUP GATE)
  查最后一条非自己 text 消息,trim 后逐字比对 → HELD + recordSeen + recordHold + 友好提示
  **豁免:与闸门①相同**(2 人 DM、--continue/--also 跳过;--send-anyway 有效时跳过)

第③闸门(权威,原子):事务内重检
  BEGIN
  → UPSERT conversation_counters(行锁,持有到 COMMIT)
  → 锁内重查最后一条 peer 消息,与草稿逐字比对
  → 相同 → ROLLBACK + recordSeen + recordHold + HELD
  → 不同 → INSERT messages → COMMIT
  **豁免:仅 2 人 DM**(cli.ts `if (cv[0].members.length > 2)` 门控,DM 内 verbatim 重复合法)
  --send-anyway / --continue / --also **均不豁免**——锁内重检是硬闸门,注释明确
  "deliberately NOT gated on !monologueBypass"(2026-07-26 事故:ethan 用 --continue 重发 "4"
  落在 olivia 的 "4" 旁边,即旧版 `!monologueBypass` 门控放行所致,已修复)
```

### 6.2 唤醒与预算参数(全部保留)

| 参数 | 值 | 位置 |
|---|---|---|
| AGENT_TURN_RATE_PER_MINUTE | 30 | scheduler.ts |
| LOW_PRIORITY_WAKE_BUDGET_PER_MIN | 20/进程 | scheduler.ts |
| STEER_RATE_PER_MINUTE | 30 | scheduler.ts |
| WAKE_FANOUT_CONCURRENCY | env | scheduler.ts |
| claim TTL | 60s | scheduler.ts |
| seen TTL | 600s | seen-boundary.ts |
| hold TTL | 120s(回合结束/ack 即清) | seen-boundary.ts |
| busy TTL | 5s(2s 续) | turn.ts |
| wake-retry 上限 | 60 次 | scheduler.ts |
| MAX_HOPS | 200 | turn.ts |
| 压缩阈值 | 上下文 75%(软)/ 95%(硬) | turn.ts |
| FAILURE_NOTICE_HOURLY_CAP | 3/agent/convo | turn.ts |
| 工具输出上限 | 8000B/跳 | turn.ts |
| monologue 闸门 | 3+ 人,10min | cli.ts |
| BYOA:防抖/信号量/spawn 间隔/冷却 | 2.5s / 6·8 / 500ms+Adaptive / 60s | daemon.ts |

### 6.3 协议不变量

- `cumora` CLI argv、输出文本、exit code(1=error/2=HELD)、`--continue/--also/--send-anyway/--attach-*` 语义
- 前端 WS 帧(message.new/reaction/typing/doc/calendar)+ REST 响应形状(`{error}`)
- `/runtime/*` API(JWT、inbox 推进 seen 语义、`probe=1` 不推进)
- 邮件地址 `<id>.<slug>@<domain>`、HMAC webhook、Resend mock 模式(`RESEND_API_KEY` 未设)
- BYOA 配对(device token、`computer.json`、per-agent JWT、`bin/.runtime-token` 刷新)

---

## 7. Yjs 协同专项

### 7.1 生态调研结论(2026-08,已核实 Yjs 官方 docs)

官方 `docs.yjs.dev/ecosystem/ports-to-other-languages` 收录两个 Go 实现:

| 项目 | 关键事实 | 风险 |
|---|---|---|
| **Deln0r/ygo** | 2026-05 创建,155★,0 open issues,MIT,纯 Go 无 CGO,Go 1.25+;V1/V2 **字节级线兼容**(158 fixture 双向 + 56 lib0 向量,CI 每次 push);完整类型集(Map/Array/Text/XML(含 Tiptap 用 XmlFragment)/UndoManager/Snapshots/Subdocs/Awareness);server 包 http.Handler 可挂载 + 可插拔 backplane(Memory/NATS);yserve 单二进制 Hocuspocus 服务器;fuzz 每日跑 | apply 吞吐 ~3.5× yjs(硬件归一化差距更大);V1 体积 1.4× yjs;无外部安全审计;yjs v14 wire 特性未跟进 |
| **reearth/ygo** | 2025-04 创建,37★,26 open issues;**Re:Earth 生产使用**;横向扩展 WS 服务器、版本化持久化、差分 fuzzing | open issues 占比高 |
| boourns/yjsgo | 嵌入 V8 跑 JS yjs(50★,2022) | 不推荐:引入 JS 引擎 |
| yjs/yjs-go | **已不存在**(pkg.go.dev 404) | 非选项 |

### 7.2 Cumora 适配设计

现状:`documents/rooms.ts` 把 Yjs update 帧封装进**自有 JSON WS 帧协议**(非标准 y-websocket),复用主 WS 连接,跨副本 Redis CH_DOCS 扇出,`document_updates` 增量持久化 + `document_snapshots` 快照。

```
Go 版只替换 CRDT 引擎:
  ygo.NewDoc(disposeFn)                          ← 替代 new Y.Doc
  ygo.ApplyUpdate(doc, binaryUpdate)             ← 替代 Y.applyUpdate
  ygo.EncodeStateAsUpdate(doc, stateVector)      ← 替代 Y.encodeStateAsUpdate
  ygo.NewAwareness(doc)                          ← 替代 y-protocols/awareness
帧协议 / document_updates 持久化 / CH_DOCS 扇出:逻辑原样,仅换实现语言
```

**PoC(2-3 天,前置验收)**:两个浏览器 tab + Tiptap(`@tiptap/extension-collaboration` + `@tiptap/y-tiptap`)实时协同;验证:①V1 更新双向应用一致;②离线重连收敛;③光标/awareness;④性能(编辑延迟、内存)。**验收不过 → 回退:文档协同保留 Node 边车(现状 rooms.ts 不动),其余 Go 化**——切面最小。

---

## 8. 测试策略

### 8.1 现有测试资产(迁移为行为基线)

| 套件 | 覆盖 |
|---|---|
| `server/src/__tests__/`(node:test 单测) | scheduler 预算、triage-core、turn-compaction、turn-stream、alerting、concurrency、cost、email-gc、document-markdown、model-policy、seen-boundary 等 25+ 文件 |
| `server/src/__integration__/` | agent-turn、agent-lifecycle、agent-memory、agent-mute、free-tier-limits、inbound、polls、shipping、runtime-server、email retry、metrics 等 20+ 文件 |
| `benchmarks/` | 真实 LLM 多 agent 场景:chain / counting / werewolf / kanban |
| CI 守卫 | `guard-big-brain`(大模型越权扫描)、`guard-llm-tracked` |

### 8.2 Go 测试体系设计

- **单测**:`internal/service/agent/turn/` 等包内测试,注入 fake RuntimeClient(§3.4 抽象的直接收益)
- **集成**:`test/` 包,同现状要求(真实 PG16+pgvector + Redis7,`INTEGRATION_DATABASE_URL` / `REDIS_URL` 门控,TRUNCATE 前校验 URL 形状防误删)
- **双跑对比(迁移期关键手段)**:Node 版与 Go 版连同一 DB/Redis,同一输入场景,对比输出(消息序列、HELD 行为、llm_calls 行)
- **benchmarks 场景回归**:chain/counting/werewolf/kanban 是"协调正确性"的终极验收,两版各跑,对比 0 dup / 顺序 / complete
- **守卫迁移**:`guard-big-brain` 等价物做成 Go CI 步骤(扫描硬编码大模型选择)

---

## 9. 风险清单与缓解

| # | 风险 | 等级 | 缓解 |
|---|---|---|---|
| 1 | Yjs 实现年轻(2025-2026 项目) | 中 | §7.2 PoC 先行;失败回退 Node 边车 |
| 2 | Responses API 与 eino-ext Chat Completions 差异 | 中 | §5.2 路径 A(自实现 BaseChatModel)保 wire 行为;路径 B 兜底需回归 |
| 3 | 工程量:后端实测 ~66K 行 TS(全仓 ~109K 行),单人 4-6 个月 | 中 | 渐进式(§12);契约清单锁边界;模块独立双跑 |
| 4 | 协调 bug 重演(seen 边界、原子去重历史教训) | 高 | §6 契约 + 现有集成测试全量迁移为基线;benchmarks 场景回归 |
| 5 | pgvector / advisory lock 迁移 | 低 | 纯 SQL 原样;缺失优雅降级保留 |
| 6 | BYOA 引擎会话行为对齐(stream-json / JSON-RPC) | 中 | 防御层清单逐项对照(COORDINATION.md);daemon 移植放最后阶段 |
| 7 | 运维切换期双系统并存 | 中 | 同一 DB/Redis 双跑;影子流量;灰度切流(§12 阶段 5) |
| 8 | 单点作者风险 | 中(团队视角) | 模块并行(§12);Go 生态社区(agent-fuse 已是 Go) |

---

## 10. 基础设施依赖(不变)

- **PostgreSQL**:CI/集成测试 `pgvector/pgvector:pg16`;生产 Cloud SQL PG(启用 pgvector);特性下限 PG 9.5+(ON CONFLICT / SKIP LOCKED)+ pgvector ≥0.5(HNSW)
- **Redis**:CI `redis:7-alpine`;特性下限 2.6+(Lua EVAL);生产私网 Redis 未 pin
- **本机 Docker 环境**:daemon 29.4.0 可用;推荐起新容器:`paradedb/paradedb:v0.22.2-pg17`(PG17+pgvector 内置,满足且超过 CI 配置)+ `redis:7-alpine`(与 CI 一致);现有 weknora 容器无宿主端口映射,不宜挪用
- **Go 工具链**:`Deln0r/ygo` 要求 Go ≥1.25(仓库现状 `agent-fuse` 为 Go 1.24)→ CI 镜像与本地工具链需同步升级
- **模型体系**:§2.6 表格全部保留(大脑 gpt-5.5 / 小脑 gpt-5.4-mini / BYOA claude-opus-4-7 pin 等)

---

## 11. 迁移路径与里程碑

```
阶段 0  PoC(2-3 天)**——已完成 2026-08-19,双轨道验收全过(详见 docs/GO_POC.md)**
  ├─ 执行清单见 `docs/GO_POC.md`(协议还原、验证矩阵、验收门、回退触发条件)
  ├─ Yjs 协同 PoC(§7.2):双 tab + Tiptap 实时协同 → ygo v1.16.0 通过(12/12)
  ├─ eino openai Responses API 桥接验证(§5.2 路径 A)→ agenticopenai.ResponsesModel 通过(5/5)
  └─ 验收门:任一不过 → 调整方案(回退 Node 边车 / 切 Chat Completions)——未触发

阶段 1  数据层 + 运行时骨架(1-2 月)**——数据层 + Redis 封装 + 最小闭环已完成(2026-08-19)**
  ├─ goose 迁移跑通现有 61 表(advisory lock 语义)→ server-go/migrations,61 表/174 索引 ✓
  ├─ gdb/pgx 封装 + go-redis 封装(seen Lua、hold GET+DEL)→ internal/infra,语义测试 4/4 ✓
  ├─ /runtime API(JWT、inbox、SSE wake-stream、runs)——`internal/runtime` 全量 surface 已落地（`7451c23`）：wake-stream SSE、cli（JWT-pinned --as）、inbox-triage/payload、persona/context/memory/climate/skills/faces/roster、status/heartbeat、typing、events、runs heartbeat/finish、triage、busy、thinking、worklog、conversation/mark-read、notices；`TestRuntimeFullSurface` 集成测试逐端点覆盖
  └─ 最小闭环:triage → turn → reply(仅基础子命令)→ internal/agent 闭环测试 2/2 ✓
     验收:agent 能在一个会话里被唤醒、回复、记 llm_calls——已达成(假模型;真模型走轨道 B 已验证的 ResponsesModel)

阶段 2  CLI 世界动作 + 协调契约(2-3 月,最大单件)**——全部完成(2026-08-19)**
  ├─ cumora 子命令移植(输出/exit code 逐字对齐)——reply/glance/inbox/memory/status/dm/doc/claim/skills/card/kanban/calendar/poll + email 提升 完成;workspace(虚拟 FS)/image 待续(阶段 3 随 storage)
  ├─ 原子去重三闸门 + monologue + email 提升——全部完成
  ├─ 唤醒调度全量(预算/静音/重试)+ agenda/stall nudge——scheduler(claim/mute/budget/fanout)+ wake-retry + stall nudge + busy 心跳 + worklog + CH_POLLS 投票唤醒 + agenda 静默扫描完成;agenda 判定/唤醒接线随 turn 装配
  ├─ 回合协议:指纹幂等 + turn-status 解析 + 语义完成验证 + steering + turn runner(hop 循环/工具回灌/每跳记账)全部完成;eino ADK 原生装配为可选演进(轨道 B 已验证)
  └─ 验收:与 Node 双跑,集成测试等价;benchmarks counting 0 dup——双跑环境待建立(阶段 5 前)

阶段 3  REST + WS + 文档(1-2 月)**——消息/会话/参与人/文档/看板/日历/投票/搜索/上传/推送/鉴权闭环 + shipping/邀请/devtools/peek/convene 合流 + 主 WS 文档 CRDT 帧合流 + WS presence 多连接归并 + shipping maintenance + devtools 单 run 详情已完成(2026-08-19)**
  ├─ REST 路由域分批迁移 + 鉴权/租户/角色——auth(me + preferences + ws-ticket + logout/auth/me + start/callback/apple 占位)、companies/projects/invitations（含公开 `GET/POST /invitations/:token` 哈希+`FOR UPDATE`+邮箱约束+幂等撤销）、me/account(软删除哨兵)+me/quota、participants/documents/boards/columns/cards/calendar/polls/search/uploads/push/admin 完成；computers/agents/observability 同步补齐（registry pairing + runtime JWT + host assignment、autonomy、agents CRUD/rehire、单 run 详情页 `agentRunDetail` 组合 run + events + llm_calls 聚合）
  ├─ WS 帧协议 + presence + 背压——主 WS 一次性 ws_tickets + hello + ping/pong 30/90s + 16 频道公司级扇出 + 2MiB/8MiB 背压完成；presence 归并通过 `presence.Tracker` 实现 ws.ts `humanConnections` Map 的多 tab/多设备 coalescing（0→1 / 1→0 flap 只在「首开 / 末闭」边界触发），并接入 `presence.Store.ResetOnBoot` 完成 ws.ts `resetHumanPresenceOnBoot` 行为（重启时不留 stale 'avail' humans，不动 agent）；文档 CRDT 帧已合流主 `/ws`（`doc.subscribe/sync/update/awareness/error`、`document.Manager`、ygo 房间、snapshot+tail、origin 抑制、60s grace、Redis doc.update/awareness remote relay），之前独立的 `cmd/documents` 维持为对照路径
  ├─ shipping 证据驱动发布生命周期——overview + feature contract/invariant/verification/release/friction/regression 六类证据 + transition 门禁完成，核心 workflow 已有 API smoke；production readback（`readback_pass` / `readback_fail`）已通过 `shippingReleaseAction` 落库（`fc5193c`），含 409 闸门（pre-succeed / 空 evidence / 非 production env）、readback_fail 的 critical friction 上推（source='production-readback'、source_key='readback:<releaseId>'、occurrence_count 累计 upsert）与 feature → building 回写，集成测试 `TestShippingProductionReadback` 覆盖完整 lifecycle；`Server.RunShippingMaintenance`（`81cf8c9`）在事务级 `pg_try_advisory_xact_lock` 保护下做两件事——过期 pending readback 翻 overdue 并落 friction + `release.readback_overdue` 事件；24h 内 `turn.completion_rejected`/`turn.protocol_violation` count ≥ 3 的 (company, agent, kind) 聚合 upsert 为 `agent-observability` friction；`TestShippingMaintenanceAdvisoryLockSingleWinner` 覆盖 4 路并发只有 1 个 winner 的多副本安全契约
  └─ 文档协同切 ygo——internal/document(ygo 房间/持久化)+ 主 WS 合流完成，经 poc 双 tab 集成 12/12 验证
     验收:前端全功能可用(Web 端)——核心域已可用；shipping maintenance / WS presence 归并 / devtools 单 run 详情均已落地
阶段 4  BYOA daemon + worker + 运维面(2-3 月)**——部分完成(2026-08-19)**
  ├─ daemon 状态机移植——`internal/computer/coordinator.go` 落地 2.5s debounce/coalescing、busy rerun、6/8 大小脑 semaphore、500ms→8s AdaptivePacer、60s engine cooldown；`orchestrator.go` 落地 in-flight ensurePod 去重 + 30s 超时 + 90% FuseAdmission
  ├─ registry/配对/runtime 链路——`internal/computer/registry.go` + `internal/computer/daemon.go` 辅助

  ├─ 15+ worker 统一——`internal/workers/sweep.go`（`4016c93`）落地 `RunEmailRetryTick`（SKIP LOCKED + 60s/5m/30m/2h/6h/24h 曲线 + terminal after 6th attempt）、`RunTrialSweepTick`（tier='pro' + pro_trial_expires_at 过期降级 free + 清 stamp）、`RunStaleAgentRunSweep`（运行超时 agent_runs 翻 skipped/idle 防 zombie 行堆积），与既有 `RefreshLlmRollup` 共同构成核心 worker 集合；boot path 上的 ticker 装配与 SIGTERM 优雅停机 wiring 仍待收尾
  ├─ in-flight run 对账（`ReconcileInFlightRuns`）：进程启动时把上一代遗留的 `running`/`thinking` 行立刻翻 `failed`（`error='run orphaned by server restart'`）。**为什么必须做**：run 的存活态只在 pod 内存 + Redis busy 租约里，DB 行要等 pod 回调 `/runtime/runs/:id/finish` 才收尾；server 重启会连 pod 一起换掉，被腰斩的 turn 永远等不到那次回调，新 pod 又只服务自己启动之后收到的唤醒、从不接管前任的 run。没有对账就只能等看门狗，期间 run 列表一直显示幽灵「仍在工作」行
  ├─ 看门狗阈值 30min → **18min**（`main.go` 的 `staleRunWatchdog`）：对账只覆盖「重启」这一种中断，崩溃/失联仍靠看门狗兜底，18min 是僵尸行的存活上界

## 12. 验收标准

- [x] 集成测试套件在 Go 上等价通过 —— Go 侧已落地等价覆盖:inbound(`TestInboundEmailPersistsThreadAndPublishes`)、polls(`TestPollExpiryTickClosesExpired` 等)、shipping(`TestShippingFeatureLifecycle`/`TestShippingProductionReadback`/`TestShippingMaintenance*`)、retry(`TestEmailRetryWithSenderResendsAndPromotes`)、free-tier(`TestFreeTierCompanyLimitBlocksFourth`/`TestFreeTierAgentAndHumanLimits`)、mute(`TestSchedulerMutePolicyParity`)、metrics(`/metrics` 带 token)、agent-turn/runtime(`TestRuntimeFullSurface`/`TestEinoTurnRunnerMultiHop`);`go test ./... -count=1` 12 包全绿、`go vet` 干净
- [x] 原子去重 —— `TestConcurrentReplyZeroDuplicates`:3 agent × 20 并发 Reply 同会话,0 重复、序列连续、全部 HELD 均为 verbatim-duplicate/monologue 拒绝(计数游戏等价物)
- [x] Yjs 协同 —— `poc` 双 tab 集成 12/12 + `internal/document` ygo 房间/持久化/主 WS 合流测试通过
- [x] llm_calls 每跳记账 —— `TestEinoTurnRunnerMultiHop` 验证每跳 ledger 行 + `TestRuntimeFullSurface` 验证 purpose 分类落库;rollup worker(`TestRollupRefresh`)聚合
- [ ] 性能 —— REST P99 smoke 已落地(`TestRESTP99BaselineSmoke`/`TestRESTConcurrentMessageSendSmoke`,远程 PG 烟雾阈值);**完整压测基线**(wrk + 本地 PG + WS 内存)留待切流前 runbook 执行
- [ ] 运维 —— **灰度切流 runbook** 待执行(见 GO_HANDOFF_FINAL「P2 剩余」:shadow traffic → 内部公司灰度 → 全量切流)

---

## 13. 附录:关键代码草图(示意,非最终实现)

### 13.1 原子去重事务(§6.1 第③闸门)

```go
func reply(ctx context.Context, me, convoID, body string, sendAnyway bool) (*CliResult, error) {
    // ① seen-cursor 预检(闸门①)+ 事务外 verbatim 预检(闸门②)
    if held, err := preflight(ctx, me, convoID, body, sendAnyway); held != nil {
        return held, nil
    }
    tx, err := pool.Begin(ctx)
    defer tx.Rollback(ctx) // 安全网;正常路径 COMMIT

    // 领 sequence:UPSERT 取行锁,持有到 COMMIT = 串行点
    var seq int
    err = tx.QueryRow(ctx,
        `INSERT INTO conversation_counters (conversation_id, next_sequence)
         VALUES ($1, 2)
         ON CONFLICT (conversation_id)
         DO UPDATE SET next_sequence = conversation_counters.next_sequence + 1
         RETURNING next_sequence - 1`, convoID).Scan(&seq)

    // 锁内重查最后一条 peer 消息(闸门③,权威;仅 members.length > 2 时执行,2 人 DM 豁免)
    var peerSeq int
    var peerBody string
    err = tx.QueryRow(ctx,
        `SELECT sequence, body FROM messages
         WHERE conversation_id = $1 AND author_id <> $2 AND kind = 'text'
         ORDER BY sequence DESC LIMIT 1`, convoID, me).Scan(&peerSeq, &peerBody)
    if err == nil && strings.TrimSpace(peerBody) == strings.TrimSpace(body) {
        // 逐字重复:ROLLBACK + HELD(--send-anyway 无效)
        recordSeen(ctx, me, convoID, peerSeq) // 展示即记录
        recordHold(ctx, me, "reply:"+convoID, peerSeq)
        return heldResult("verbatim duplicate of the immediately-prior peer post"), nil
    }

    _, err = tx.Exec(ctx,
        `INSERT INTO messages (id, conversation_id, author_id, kind, body, sequence, company_id)
         VALUES ($1,$2,$3,'text',$4,$5,$6)`, newID(), convoID, me, body, seq, companyID)
    tx.Commit(ctx)
    // ③ 之后:recordSeen(own seq) + Redis publish CH_MESSAGE_NEW
    return okResult(seq), nil
}
```

### 13.2 seen 游标 Lua(原样迁移)

```lua
-- 单调不减 SET:ARGV[1] > 现值(或键不存在)才写入,成功则刷新 TTL
if redis.call('EXISTS', KEYS[1]) == 0
   or tonumber(redis.call('GET', KEYS[1])) < tonumber(ARGV[1]) then
  redis.call('SET', KEYS[1], ARGV[1], 'EX', ARGV[2])
  return 1
end
return 0
```

### 13.3 唤醒调度框架

```go
func (s *Scheduler) run() {
    sub := s.redis.Subscribe(ctx, redisChMessageNew)
    for msg := range sub.Channel() {
        ev := parseMessageNew(msg)
        // 多副本去重:claim 唯一执行者
        if !s.claim(ctx, "cumora:msg-new:"+ev.MessageID, 60*time.Second) {
            continue
        }
        s.wg.Go(func() { s.fanOutWake(ctx, ev) }) // 信号量限并发
    }
}

func (s *Scheduler) fanOutWake(ctx context.Context, ev MessageNewEvent) {
    for _, recipient := range ev.Recipients { // 排除作者
        if muted && !shouldDeliverToMutedAgent(...) { continue }
        if !consumeAgentTurnToken(ctx, recipient) { continue } // 30/min fail-open
        verdict := s.triage.Gate(ctx, recipient, ev) // 硬判定或小模型
        if !verdict.Actionable { continue }
        s.wakeOne(ctx, recipient, reasonMessageNew, ev) // 云:ensurePod / BYOA:SSE
    }
}
```

### 13.4 turn 循环(Eino TurnLoop 映射)

```go
loop := adk.NewTurnLoop(adk.TurnLoopConfig[string, *schema.Message]{
    GenInput: func(ctx context.Context, loop *adk.TurnLoop[string, *schema.Message], items []string) (*adk.GenInputResult[string, *schema.Message], error) {
        // 组装:指纹幂等检查 + inbox 渲染 + memory + climate + roster + triage note
        if isDuplicateFingerprint(...) { return &adk.GenInputResult{Skip: true}, nil }
        return &adk.GenInputResult[string, *schema.Message]{
            Input: &adk.TypedAgentInput[*schema.Message]{Messages: buildTurnPrompt(...)},
        }, nil
    },
    PrepareAgent: func(...) (adk.Agent, error) { return agent, nil }, // ChatModelAgent + tools
    OnAgentEvents: func(ctx, tc, events) error {
        // 逐事件:记账(callbacks 已做)/ 状态广播 / turn-status 协议解析
        // 终态 → verifyTerminalCompletion(小模型核查)→ 不通过则继续
    },
})
loop.Run(ctx)
// steer 入口:loop.Push(newMsg, adk.WithPreempt[string, *schema.Message](adk.AfterToolCalls))
```

---

## 14. 参考文档

- `docs/COORDINATION.md` — 防御层清单(迁移 daemon/turn 时必须逐项对照)
- `docs/BYOA.md` — BYOA 架构与配对流程
- `docs/email.md` — 邮件架构
- `docs.yjs.dev/ecosystem/ports-to-other-languages` — ygo 收录页
- `github.com/Deln0r/ygo`、`github.com/reearth/ygo` — Go Yjs 实现
- `github.com/cloudwego/eino`、`eino-ext` — LLM 编排框架
- `github.com/gogf/gf` — GoFrame 文档
