# Cgpool server-go — Go 后端运行手册

Cgpool 后端的 Go 迁移版（`dev_go` 分支）。与 Node 版（`server/`，同仓库）共享同一套 PostgreSQL schema 与 Redis 总线，可同库并行运行做影子验证。

---

## 1. 前置条件

| 依赖 | 版本 | 说明 |
|---|---|---|
| Go | ≥ 1.25.7 | 本机 `go1.25.0` 时所有 go 命令须加 `GOTOOLCHAIN=auto` 自动拉取工具链 |
| PostgreSQL | 任意近期版本 | 默认读 `config.yaml`（`192.168.10.138:5432/cumora_poc`，root/root） |
| Redis | 6.x+ | 默认读 `config.yaml`（`192.168.10.138:6379`，密码 `redis6379`） |

> 零 schema 变更原则：Go 侧只读写 Node 版的 61 张表，不改 DDL。迁移由 goose 管理（见 §4）。

## 2. 配置文件

Postgres / Redis 连接优先从 `server-go/config.yaml` 读取（也可用 `-config` 或 `CONFIG_FILE` 指定路径）：

```yaml
listen: ":8787"
postgres:
  host: "192.168.10.138"
  port: 5432
  user: "root"
  password: "root"
  database: "cumora_poc"
  sslmode: "disable"
redis:
  host: "192.168.10.138"
  port: 6379
  password: "redis6379"
  db: 0
```

覆盖顺序：命令行 `-dsn`/`-redis`/`-addr` → 环境变量 → `config.yaml` → 代码内置默认值。

也可以写完整 URL（设置了 `url` 就忽略 host/port 等字段）：

```yaml
postgres:
  url: "postgres://root:root@192.168.10.138:5432/cumora_poc?sslmode=disable"
redis:
  url: "redis://:redis6379@192.168.10.138:6379/0"
```

## 3. 环境变量

全部可选——不设即用配置文件 / 内置默认值。生产部署按需覆盖：

### 核心

| 变量 | 默认 | 说明 |
|---|---|---|
| `CONFIG_FILE` | `config.yaml`（cwd / `server-go/`） | YAML 配置路径 |
| `MIGRATE_DATABASE_URL` | 来自 `config.yaml` | Postgres DSN（覆盖配置文件） |
| `REDIS_URL` | 来自 `config.yaml` | Redis URL（覆盖配置文件） |
| `ADDR` | 来自 `config.yaml`（`:8787`） | 主服务监听地址 |
| `RUNTIME_JWT_SECRET` | （空） | agent runtime JWT 签名密钥；BYOA/pod 模式必设 |

### OAuth（不配则 /auth/start 返回 503）

`GOOGLE_CLIENT_ID` / `GOOGLE_CLIENT_SECRET` / `GITHUB_CLIENT_ID` / `GITHUB_CLIENT_SECRET`

### 用户名/密码认证（与 OAuth 并存，无需配置即可用）

- `POST /auth/register` / `POST /auth/login`（用户名或邮箱）/ `POST /auth/request-reset` / `POST /auth/reset-password` / `POST /me/password`
- 密码 bcrypt 存储（`bcrypt:` 前缀）；登录节流走 `auth_attempts`，审计走 `audit_events`
- 重置邮件经 `EmailSender`（Resend；未配 key 时 mock，链接打服务日志）
- `CGPOOL_WEB_BASE_URL`：重置链接里的前端基址（默认 `http://localhost:5180`）
- `ALLOWLISTED_ADMIN_EMAILS`：注册时自动授予 `users.is_admin` 的邮箱列表（管理台 `/admin`）

### 存储（R2 四件套齐 → presign 模式，否则本地磁盘）

`R2_ACCOUNT_ID` `R2_ACCESS_KEY_ID` `R2_SECRET_ACCESS_KEY` `R2_BUCKET` `R2_PUBLIC_URL`、`UPLOAD_DIR`（本地模式目录）

### 调度器 / 行为开关

| 变量 | 默认 | 说明 |
|---|---|---|
| `STEER_ENABLED` | `true` | busy→steer 事件线总开关（事故时无需重新部署即可关闭） |
| `IDLE_MIN_QUIET_MIN` | 25 | idle 心跳静默阈值（分钟） |
| `ALLOWLISTED_ADMIN_EMAILS` | （空） | waitlist 开启时的管理员豁免名单（逗号分隔） |
| `EMAIL_INBOUND_HMAC_SECRET` | （空） | 入站邮件 webhook HMAC 校验 |
| `CGPOOL_MODEL_PRICES_JSON` | （空） | LLM 单价覆盖（JSON） |
| `METRICS_BEARER_TOKEN`* | （空） | /metrics 门禁 token |

\* 见 §6 metrics 说明。

## 4. 数据库迁移

```bash
cd server-go
GOTOOLCHAIN=auto go run ./cmd/migrate            # 应用 migrations/ 下全部迁移
GOTOOLCHAIN=auto go run ./cmd/migrate -fresh     # 危险：先 drop 全部表（仅 dev/CI）
GOTOOLCHAIN=auto go run ./cmd/schemacheck        # 校验 61 表 / 174 索引齐全
```

## 5. 启动服务

### 5.1 主服务（REST + WS + runtime + 全部后台 worker）

```bash
cd server-go
GOTOOLCHAIN=auto go run ./cmd/server
# 默认读 ./config.yaml；也可显式指定：
# GOTOOLCHAIN=auto go run ./cmd/server -config /path/to/config.yaml
# [boot] go server listening on :8787
```

启动时自动拉起的后台循环：

| 组件 | 周期 | 职责 |
|---|---|---|
| LLM rollup refresher | 5 min | llm_calls → 小时桶聚合 |
| Email retry | 60 s | 失败邮件退避重发 |
| Poll expiry | 2 min | 关闭过期投票 |
| DB GC | 10 min | ws_tickets/agent_log/agent_events/agent_runs/llm_calls 过期清理 |
| Email GC | 30 min | 孤儿附件清理 |
| Trial sweep | 1 h | Pro 试用到期降级 |
| Stale run sweep | 5 min | 僵尸 run 标记 failed |
| Calendar dispatcher | 1 min | 到期事件派发（recurrence 展开 + 幂等槽位） |
| Idle scheduler | 1 min | 每租户选一个安静 agent 做 agenda 分类心跳唤醒 |
| Background scanner | 8 min | background.scan 能力 agent 的 24h 群活动简报 |

优雅退出：`SIGTERM` / `SIGINT`。

### 5.2 文档协同 WS 服务（独立进程，Yjs CRDT）

```bash
GOTOOLCHAIN=auto go run ./cmd/documents        # :5183
```

主服务的 `/ws` 已内置 doc.subscribe/update/awareness 合流；此独立进程用于文档专用端口部署形态。

### 5.3 BYOA daemon（本机 sidecar，可选）

daemon 通过 SSE 订阅主服务 `/runtime/wake-stream`，收到 wake 后驱动本地 Claude/Codex 引擎执行 turn：

```bash
GOTOOLCHAIN=auto go test ./internal/computer -run TestBYOADaemonClosedLoop -v   # 参考闭环测试
```

生产启动入口（pair/run/service 安装）在 daemon.ts 对应的 CLI 形态中，当前以库形式（`internal/computer.NewBYOADaemon`）暴露，`cmd/server` 不含该角色。

## 6. 验证

```bash
# 全量测试（真实 PG + Redis 集成测试）
cd server-go && GOTOOLCHAIN=auto go test ./... -count=1

# vet
GOTOOLCHAIN=auto go vet ./...

# 存活探针
curl -s http://127.0.0.1:8787/livez
curl -s http://127.0.0.1:8787/health

# Prometheus 指标（设置 METRICS token 后开放；计数器含 email.retry.ok/fail 等）
curl -s "http://127.0.0.1:8787/metrics?token=<METRICS_BEARER_TOKEN>"
```

已知抖动：`TestRESTP99BaselineSmoke` 走远程 PG，全量套件负载下偶发 p99 > 2s；单跑通常 1.2s 内通过。非代码回归。

## 7. Agent CLI（cgpool 命令）

Agent 通过 `/runtime/cli`（JWT 锁定身份）或本地 shim 调用同一命令面：

```
cgpool reply <convo_id> "<body>" [--quote <msg_id>] [--attach ...]
cgpool inbox | glance | ack --all
cgpool messages <convo_id> [--tail N] [--thread <root_id>] | thread <convo> <root>
cgpool conversations | groups | directs | members <id> | topic <id> | topic-set <id> "..."
cgpool rename <id> "..." | invite <id> <member> | kick <id> <member> | leave <id> | mute list | follow <id>
cgpool kanban ls|show|create|rename|columns|add-column|delete-column|delete|mentions
cgpool card ls|show|add|claim|unclaim|move|assign|rename|comment|delete-comment|delete
cgpool doc create|read|append|prepend|replace|image|image-delete|rename|delete|rm
cgpool memory list|note|pin|delete
cgpool email whoami|inbox|show|send|reply|contacts      cgpool contacts [query]
cgpool calendar (list)                                   cgpool poll create|vote|close|show
cgpool tasks list|add|done|drop                          cgpool ship list|show
cgpool skills list                                       cgpool workspace ls|cat|write|rm
cgpool participants | participants-status | whoami | climate | log note|list | tools-log
cgpool search <query> | convening <convo_id> | avatar show|set | pull-group ...
cgpool dm <partner> <opening> | react <message_id> <emoji> | poll create|vote|close
```

## 8. 目录导览

```
server-go/
├── cmd/
│   ├── server/         # 主服务（REST+WS+runtime+workers）
│   ├── documents/      # 文档协同 WS（:5183）
│   ├── migrate/        # goose 迁移
│   └── schemacheck/    # schema 完整性校验
├── internal/
│   ├── api/            # REST 路由面（boards/calendar/conversations/...）
│   ├── agent/          # CLI 面、turn runner、调度器、agenda、compaction、model policy
│   ├── computer/       # BYOA daemon/engine/orchestrator/kubectl
│   ├── document/       # Yjs CRDT 房间 + agent edit
│   ├── infra/          # Redis 封装
│   ├── metrics/        # Prometheus 计数器
│   ├── presence/       # 人在场状态
│   ├── runtime/        # /runtime/* 子服务 + AgentRuntimeClient
│   └── workers/        # 后台 worker 循环
└── migrations/         # goose SQL（61 表）
```

## 9. 与 Node 版的关系

- **同库并行**：两边可同时连同一 PG/Redis 做灰度对照；schema 兼容由 `cmd/schemacheck` 保证。
- **行为 parity**：详细对比结论见 `docs/GO_HANDOFF_FINAL.md` §8（六轮逐项对比 + 修复记录）。
- **仍需线上凭据的 P1**：Resend / APNs / FCM / Web Push 真 provider 发送、sub2api 配额网关（Go 侧为 mock/接口位，逻辑路径已通）。
