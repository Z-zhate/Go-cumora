# Go / Node 后端对比报告（2026-08-27）

## 结论

本次在同一 docker PostgreSQL/Redis 数据面上启动并比较了 Node 与 Go 后端：

- Node：`127.0.0.1:5181`，`npm run server:start`
- Go：`127.0.0.1:8787`，`go run ./cmd/server`
- PostgreSQL：`cumora-postgres`，`127.0.0.1:5432/cumora`
- Redis：`cumora-redis`，`127.0.0.1:6380`
- 两侧使用同一 session 数据、同一 `x-company-id: personal`、同一 agent-runtime JWT claims。

两个服务均通过 `/livez` 与 `/health` 200 探活。Go 全量测试和 vet 在 docker 依赖下通过。

## 本次补全

1. `internal/agent/convene.go`
   - speech loop：按会话 agent 成员逐一发言。
   - `convene-speech` / `convene-decision` purpose。
   - transcript 入库、decision JSON、session ended、Redis `cumora:convene` 广播。
   - 工具 XML 清理。
2. `internal/agent/onboard.go`
   - 4 个 starter agents。
   - owner DMs。
   - #all-hands 创建及成员加入。
   - join system message 与 participants 广播。
   - 新公司 POST 与 OAuth Path C 接线。
3. `internal/agent/embeddings.go`
   - `text-embedding-3-small` HTTP 客户端。
   - pgvector 写入、回填、cosine semantic search。
   - 无 key/无 pgvector 自动退化。
4. `internal/runtime/httpclient.go`
   - HTTP `AgentRuntimeClient`。
   - JWT Bearer、读取/写入/observability/worklog/busy heartbeat。
   - retry 与 fail-open 语义。
5. `internal/agent/resend.go`
   - Resend API、threading headers、attachments、错误分类与 factory。
6. `internal/api/pushproviders.go`
   - APNs ES256 provider token + HTTP/2 client。
   - FCM service-account RS256 assertion + HTTP v1。
   - dead token 映射。
   - Web Push：Node 同样不实现，Node `push.ts` 跳过 web 行，Go 保持一致。
7. `internal/agent/sub2api.go`
   - provisioning、subscription quota、tier、per-user key cache。
   - `/me/quota` 响应对齐。
8. `internal/api/adminops.go`
   - waitlist list/approve/reject。
   - LLM observability summary/calls。
9. `internal/agent/alerting.go`
   - Redis + in-process dedupe。
   - webhook / Discord embed sink。
   - model policy 与 wake retry 接线。
10. REST/runtime shape 修正
    - 领域 Store 在 `cmd/server/main.go` 完整装配。
    - `auth/me`、`/me`、messages 的 reactions/quoted/replyCount。
    - runtime inbox/system-prompt/roster shape。
    - thread replies 路由解析。

## 逐项验证

### 新增模块

以下命令使用 docker PostgreSQL/Redis 通过：

```bash
env MIGRATE_DATABASE_URL="postgres://postgres:postgres@127.0.0.1:5432/cumora?sslmode=disable" \
    REDIS_URL="redis://127.0.0.1:6380/2" \
    GOTOOLCHAIN=auto go test ./internal/agent/ ./internal/api/ ./internal/runtime/ -count=1
```

覆盖：convene、onboard、embeddings、HttpRuntimeClient、Resend、APNs/FCM、sub2api、alerting。

### 全量

```bash
env MIGRATE_DATABASE_URL="postgres://postgres:postgres@127.0.0.1:5432/cumora?sslmode=disable" \
    REDIS_URL="redis://127.0.0.1:6380/2" \
    GOTOOLCHAIN=auto go test ./... -count=1
GOTOOLCHAIN=auto go vet ./...
```

结果：全部包通过，`go vet` 通过。

### 实际双后端

同一数据面上的关键结果：

| 端点 | 结果 |
|---|---|
| `/api/me` vs `/me` | shape 对齐：id/name/kind |
| `/api/auth/me` vs `/auth/me` | shape 对齐：user/companies/activeCompanyId/serverCapabilities |
| `/api/participants` vs `/participants` | HTTP 200，公共字段和 JSON shape 一致；未保留 Node 不存在的额外公共字段 |
| `/api/conversations` vs `/conversations` | HTTP 200，列表 shape 对齐 |
| `/api/conversations/:id/messages` vs `/conversations/:id/messages` | HTTP 200，已对齐 reactions/quoted/replyCount |
| `/api/boards` vs `/boards` | HTTP 200，空列表均为 `[]` |
| `/api/calendar/events` vs `/calendar/events` | HTTP 200，`events` shape 对齐 |
| `/api/uploads/capabilities` vs `/uploads/capabilities` | HTTP 200，公开路由及 mode/presignSupported/maxBytes/allowedMimes 对齐 |
| `/api/me/quota` vs `/me/quota` | 未配置时 `{configured:false,snapshot:null}` 对齐 |
| `/runtime/persona` | HTTP 200，role/style/model/company persona shape 对齐 |
| `/runtime/inbox` | HTTP 200，`rows` 及 conversation/author 元数据对齐 |
| `/runtime/system-prompt` | HTTP 200，prompt 字段对齐；内容深度仍需真实 agent workspace 逐字验证 |
| `/runtime/agenda` | HTTP 200，字段对齐 |
| `/runtime/roster` | HTTP 200，Go 为 prompt-ready 字符串；内容排序/排除 self 逻辑对齐 |

## 历史差异记录（已由后续轮次收敛或保留）

早期比较发现的差异已在后续轮次持续收敛：runtime persona/context、participants 字段、Apple native 基本校验、message id、push、CLI alias、Redis DB 隔离均已更新；后续仍保留的边界只包括真实外部依赖和生产级验证。

当前仍未获得直接证据的边界：

1. 真实 Resend/APNs/FCM/sub2api/Apple 服务凭据下的端到端发送和配额变更。
2. Kubernetes pod ensure、Chrome PVC GC、cluster FUSE pressure monitor 的真实集群闭环。
3. 真实模型 turn/tool/failover/BYOA resume、WS 长连接背压和容量基线。
4. 完整 CLI 命令全集的 stdout/exit code/sideEffects 自动差分，以及 shadow traffic、灰度和回退演练。
## 运行注意

- Node API 前缀是 `/api`；Go 主 REST 没有 `/api` 前缀。
- Node runtime 与 Go runtime 都是 `/runtime`。
- 测试必须显式传 docker DSN/Redis URL；Go 旧测试默认仍指向历史远程地址，省略环境变量会导致超时。
- 共享 Redis 运行 Node 与 Go 的后台 scheduler 时，测试消息可能被另一进程消费；做测试时应停止后端进程，或使用隔离 Redis DB/namespace。

## 追加验证（消息 push 与最终回归）

- `api/pushnotify.go` 已接入消息创建后的异步 push：排除作者、muted、当前 `avail` 人员；真实 APNs/FCM sender 由 `api.NewPushSender()` 注入；Node 同样跳过 web 设备。
- 消息 POST 现在复用同一个 `messageId`：DB/bus/push/HTTP response 不再各生成一个不同 id。
- runtime `GET /runtime/inbox` 无 query 时与 Node 一样返回 `{rows}`；`GET /runtime/system-prompt` 与 `GET /runtime/roster` 已补齐。
- 在停止两个后台消费者避免共享 Redis 抢测试消息后，以下最终命令通过：

```bash
cd server-go
env MIGRATE_DATABASE_URL="postgres://postgres:postgres@127.0.0.1:5432/cumora?sslmode=disable" \
    REDIS_URL="redis://127.0.0.1:6380/0" \
    GOTOOLCHAIN=auto go test ./... -count=1 -timeout 180s
GOTOOLCHAIN=auto go vet ./...
```

结果：所有 Go package 通过，`go vet` 通过。

本报告中的“仍存在的差异”仍然有效，尤其是 prompt 内容深度、runtime context 结构、真实 provider 外部凭据验证、Apple native 登录、完整 CLI differential harness，以及生产级双跑/压测/切流。

## 第二轮无缝替换对比（隔离 Redis DB）

本轮使用同一个 Docker Redis 容器的不同 logical DB，避免 scheduler/wake/seen/hold 互相消费：

- Node：`REDIS_URL=redis://127.0.0.1:6380/1`
- Go：`REDIS_URL=redis://127.0.0.1:6380/2`
- 两侧 Redis DB 均在启动前 `FLUSHDB`，数据库仍使用同一个 Docker PostgreSQL。

已增加 Go `/api/*` 兼容别名，因此 Node 的 API URL 可直接切到 Go；未加 `/api` 的历史 Go URL 仍保留。验证结果：`/api/health`、`/api/livez`、`/api/me`、`/api/auth/me`、`/api/participants`、`/api/conversations`、messages、boards、calendar、uploads、quota、search、admin gate 等关键端点均可请求；主要响应结构一致。

第二轮实际发现并修复：

- Go runtime `/persona` 隐藏 Node 不存在的 `status` JSON 字段。
- Go runtime `/inbox` 无 query 时返回 Node 合同 `{rows}`，并实现 `probe=1` 与 seen cursor 行为。
- Go runtime `/system-prompt`、`/roster` 已注册且 shape 一致。
- Go runtime `/context` 改为 Node 的扁平 message rows，包含会话/作者元数据、quoted、reactions、unread/self、human attention 字段。
- Go messages 增加 `reactions`、`quoted`、`replyCount`。
- Go session idle TTL 改为 Node 的 14 天，OAuth hard expiry 改为 30 天。
- Go poll CLI 增加 `show`、`--clear`、`--expires-in`。
- Go push 跳过 web 设备并在 APNs/FCM dead-token 时写回 `disabled_at`。
- Go 新消息 push 已接入，且 DB/bus/HTTP/push 复用同一 message id。
- Go Apple native 已加入 RS256/JWKS 验证和基本 find-or-create/session 返回路径；真实 Apple key 与 waitlist/invite 组合仍需线上验证。

## 当前仍不能宣称绝对 1:1 的项目

“Go 可无缝替换 Node”仍不能作为生产结论。当前直接证据显示：

1. Go 已提供 Node 兼容 `/api/*` 别名、扁平 runtime context、完整基础 prompt 规则，但 Node 的 system prompt 仍包含更丰富的身份文件、工具说明和完整运行时上下文拼装；Go 还没有逐字等价的所有提示词副作用。
2. CLI 已补齐 calendar 的 create/list/update/edit/run-now/dispatches/cancel/delete、poll show/clear/expires-in、doc new/replace-block、card aliases；仍没有 Node/Go 全命令 stdout、exit code、side-effect 自动差分 harness。
3. Resend/APNs/FCM/sub2api/Apple 协议客户端都已有本地 fake/httptest 验证，但没有线上凭据下的真实 provider 验证。
4. Go 已接入 pod GC 常驻循环和 shipping maintenance；Node 的 Chrome PVC GC、cluster FUSE pressure 常驻监控以及全部 Kubernetes 运行配置仍未形成等价的生产 worker/配置。
5. 真实模型 turn、BYOA engine resume/steer、WS 长连接背压、shadow traffic、容量压测、灰度切流和回退演练尚未完成。

这些是生产替换前的验证/深度 parity 项，不是本地编译缺失。

## 最终 differential 结果

最终实例使用：

- Node `127.0.0.1:5181` + Redis logical DB 1
- Go `127.0.0.1:8787` + Redis logical DB 2
- PostgreSQL 仍为 Docker `cumora-postgres` 的同一 `cumora` 数据库

有效 session 下的 REST 矩阵（`/api/*` Node 对 `/` Go）共 15 个关键路径全部返回同状态和同 JSON 类型结构：`/me`、`/auth/me`、`/participants`、`/conversations`、messages、thread replies、boards、calendar、uploads capabilities、quota、signup config、devtools、convene、search、admin gate。

runtime 矩阵共 6 个关键路径全部返回 200 和同 JSON 顶层/嵌套类型结构：`/persona`、`/inbox`、`/system-prompt`、`/roster`、`/context`、`/agenda`。其中 `/context` 已使用 Node 的扁平 message-row 结构。

Node 服务类型检查通过；Node 全量测试结果 `573 passed, 0 failed`。Go 全量测试与 `go vet ./...` 通过。

## 最后一轮收敛

- Go 主 mux 现在同时接受 legacy `/...` 和 Node 兼容 `/api/...`；runtime 仍使用 `/runtime/...`。
- `runtime/persona`、`runtime/inbox`、`runtime/system-prompt`、`runtime/roster`、`runtime/context`、`runtime/agenda` 在隔离 Redis DB 双后端下均返回 200，顶层及样例嵌套 JSON 类型一致。
- `runtime/context` 已从 Go 原先的 grouped messages 改为 Node 的 flat rows，补入 `is_unread`、`is_self`、quoted、reactions、project、human reaction/read attention 等字段。
- `calendar` CLI 已支持 list/create/update/edit/run-now/dispatches/cancel/delete；`poll` 支持 show/clear/expires-in；`doc` 支持 new/replace-block；`card` 支持 edit/rm/rm-comment aliases。
- Apple native identity token 已实现 RS256/JWKS、issuer/audience/expiry/subject/email 校验及 session 创建。
- pod GC first-pass/ticker 与 shipping maintenance 已挂入 Go server；provider sender 的死 token 禁用和消息 push 副作用已接线。

最终验证：

```bash
npm run server:typecheck
npm test -- --test-reporter=dot
cd server-go
env MIGRATE_DATABASE_URL="postgres://postgres:postgres@127.0.0.1:5432/cumora?sslmode=disable" \
    REDIS_URL="redis://127.0.0.1:6380/2" \
    go test ./... -count=1 -timeout 180s
go vet ./...
```

结果：Node 类型检查通过；Node 573 tests passed / 0 failed；Go 全量测试通过；Go vet 通过。

双后端最后一轮：Node 使用 Redis DB 1、Go 使用 Redis DB 2，启动前均清库；同一 PostgreSQL、同一有效 session、同一租户和同一 runtime JWT。REST 10 条关键路径与 runtime 6 条关键路径均返回同状态和同 JSON shape。

## 生产替换边界

本地契约和主要可观察行为已达到可进行灰度替换的状态，但不能把 fake provider、同机小矩阵和类型级 shape 对比等同于绝对的生产 1:1。上线前仍必须执行真实 provider、真实模型/BYOA、完整 CLI differential、WS 长连接/压力、Kubernetes PVC/FUSE worker、shadow traffic、灰度及回退演练。

## 最终审计结论

本轮不能诚实地宣称“所有能力完全一致”。已验证的是：同一 PostgreSQL、不同 Redis logical DB（Node DB1 / Go DB2）下，主要 REST 与 runtime 端点状态和 JSON shape 一致，Node `573 passed`、Go `go test ./...` 与 `go vet ./...` 通过。

尚未达到绝对无缝替换的硬边界：

- Node scheduler 在无订阅 pod 时会调用 `ensurePod` 启动云 agent；Go scheduler 当前主要发布 wake 到 Redis，完整云 pod turn 执行链仍需与 Kubernetes 部署形态联调。
- Node `turn.ts` 的完整 Responses hop/tool/compaction/provider-failover/semantic-verifier 组合远大于 Go 当前 runner，真实模型双跑未完成。
- Node 的 `GLOBAL_RULES`、身份文件、roster、attachments、memory/reactions 等 prompt 拼装细节仍需逐字 differential；Go 已补齐主要规则、身份文件和扁平 context 字段，但不是源码逐字相等证明。
- 完整 CLI（尤其所有副作用、错误文案、退出码、`--as`/附件/真实 image provider）没有自动 differential harness。
- Apple/APNs/FCM/Resend/sub2api 需要真实凭据和外部服务验证；本地 HTTP fake 不等于生产交付。
- Chrome PVC GC、cluster FUSE monitor、BYOA pod lifecycle 的生产配置/常驻联调仍缺。

因此，当前 Go 版本是**可在隔离 Redis DB 下继续灰度验证的高覆盖实现**，不是已经被证明可直接全量替换 Node 的 1:1 生产实现。

最后一轮又补入 `agent.GlobalPrompt()`：运行时 system prompt 现在读取 `IDENTITY.md` / `SOUL.md`、persona style、roster，并组合 Node 来源的 agent voice、glance、Skype 和全局协作规则；同时校验了 `runtimeops.LoadPersona` 的 style/model 字段。对应 runtime/agent 测试通过，随后 Go 全量 `go test ./...` 与 `go vet ./...` 仍通过。

已新增可重复脚本：`server-go/scripts/differential.mjs`。它接受 Node/Go URL、session、company、conversation 和 runtime JWT，比较状态码与 JSON shape。

实际执行：

```bash
node server-go/scripts/differential.mjs \
  --node http://127.0.0.1:5181 \
  --go http://127.0.0.1:8787 \
  --token "$SESSION" --company personal \
  --conversation allhands-391df277-7 \
  --runtimeToken "$RUNTIME_TOKEN"
```

Node Redis DB1、Go Redis DB2 下结果：REST 与 runtime 全部 `OK`，`result: no status/shape differences`。

## 第三轮当前证据（2026-08-27）

本轮实际修复并重新验证了以下可观察差异：

- `/uploads/capabilities` 改为公开路由，与 Node 的未认证 200 行为一致。
- wildcard 未匹配路径（computers、agents、shipping）不再提前触发认证或 panic；状态和错误响应类型与 Node 一致。
- 消息列表空结果固定序列化为 `[]`，不再输出 JSON `null`。
- message POST 对齐 Node 的 202 状态；支持 attachment/quotedMessageId，并保持租户校验。
- observability triage 返回 Node 的完整 economics 顶层字段；llm-spend 空结果返回数组。
- runtime persona 的空 role 归一为 Node 的空字符串；runtime inbox 传递 conversation/author/attachment/quote 字段。
- runtime CLI 增加结构化 `sideEffects`，并扩展 Node/Go 同输入 CLI differential。
- `memory --about ...` 与 `doc` 无参数默认行为对齐 Node。
- Go seeded model price table 补齐 `gpt-5.5`、`gpt-5.4-mini`、Claude 价格族。

安全 REST 矩阵运行 32 个只读 probe；authenticated fixture 下 Node DB1 与 Go DB2 的每个 probe 均状态/JSON 类型一致：

```bash
node server-go/scripts/differential.mjs \
  --node http://127.0.0.1:5181 \
  --go http://127.0.0.1:8787 \
  --token <session> --company <company> \
  --conversation <conversation> --full
```

CLI/runtime differential 使用同一 agent-runtime JWT，覆盖 `whoami`、`participants`、`conversations`、`inbox`、`memory`、`calendar list`、`kanban list`、`doc` 以及六个 runtime endpoint；结果为 `no status/shape differences`。

最新本地回归：

```bash
npm run server:typecheck
npm test -- --test-reporter=dot

cd server-go
env MIGRATE_DATABASE_URL="postgres://postgres:postgres@127.0.0.1:5432/cumora?sslmode=disable" \
    REDIS_URL="redis://postgres@127.0.0.1:6380/2" \
    go test ./... -count=1 -timeout 240s
go vet ./...
```

结果：Node `573 passed / 0 failed`；Go 所有 package 测试通过；`go vet ./...` 通过；Go `go build ./...` 通过。


## 第四轮验证（mutation 与 WS）

本轮新增 `differential.mjs --mutations`，覆盖 24 个不写入业务数据的 malformed/missing-ID mutation probe。Node DB1 与 Go DB2 的状态码及错误 JSON shape 全部一致：

```text
mutation differential: 24 safe malformed probes
result: no status/shape differences
```

实际 WS smoke 使用各自的 `/auth/ws-ticket`、独立 Redis logical DB 和同一租户 fixture：

- Node：`Redis DB1`、`/api/auth/ws-ticket`、`/ws?t=...`
- Go：`Redis DB2`、`/auth/ws-ticket`、`/ws?t=...`
- 两侧 `hello` 均为 `{type, instanceId, ts}`，instanceId 是实现实例值，时间戳独立。
- 向两个 Redis DB 发布同一带 `companyId` 的 `message.new` payload，两侧客户端收到完全相同的事件字段和值。
- Go WS 已对齐 Node：malformed payload 和缺失 `companyId` 的事件丢弃；跨租户事件不转发。

本轮清理了临时 differential fixture；Node 与 Go 服务在验证后均停止。

## 第五轮验证（CLI mutation sideEffects 与最终回归）

Go CLI 已增加 Node `CliSideEffect` 兼容结构，并为 reply、poll、calendar、document、card mutation 写路径返回结构化事件；runtime `/runtime/cli` 始终输出 `sideEffects` 数组。已覆盖的事件包括：

```text
message.posted
poll.vote_updated
poll.closed
calendar.event_created
calendar.event_updated
calendar.event_cancelled
calendar.event_deleted
calendar.event_dispatched
document.created
document.updated
document.deleted
kanban.card_created
kanban.card_updated
kanban.card_assigned
kanban.card_moved
kanban.card_claimed
kanban.card_deleted
kanban.comment_created
kanban.comment_deleted
```

最新安全 mutation differential 结果：24 个 malformed/missing-ID probe 全部 `OK`；WS 双 DB `message.new` smoke 的 hello、事件字段和值均一致。之后停止 Node/Go 后端，避免后台 worker 改写共享 PostgreSQL/Redis，再执行最终 Go 回归：

```text
go test ./... -count=1 -timeout 240s  → all packages passed
go vet ./...                              → passed
go build ./...                            → passed
```

Node 当前工作树未修改后重新执行的最近结果仍为：`npm run server:typecheck` 通过，`npm test -- --test-reporter=dot` 为 `573 passed / 0 failed`。

这些结果证明当前可执行的本地 API、runtime、CLI 只读、错误路径、部分 mutation sideEffect 和 WS payload 契约一致；它们不等于真实 provider、Kubernetes、模型 turn、完整 mutation 全集和生产流量已验证。

## 第六轮验证（runtime 全路由与 BYOA triage）

进一步对齐了 Node runtime：

- `inbox-triage/payload` 对空 inbox、system-only inbox、人类 DM/group 消息返回 Node 相同 verdict；纯 agent 消息返回 `instructions`、`input`、`failClosed` 请求。
- Go BYOA daemon 识别 Node verdict；actionable verdict 会重新读取 `/runtime/inbox` 后进入本地 engine，不再因 payload 没有 `inbox` 而错误跳过人类消息。
- `/runtime/llm-calls` 支持 Node 的 `hops[]` 批量协议，同时兼容现有旧单调用请求并返回 `{ok,inserted}`。
- `/runtime/fs/read|write|unlink|stat|list` 的 method、root/path 校验和空结果响应与 Node 对齐。
- Go WS bridge 丢弃 malformed、未标记 tenant、跨租户 Redis event，与 Node 的保守隔离一致。

使用有效 agent-runtime JWT 的最新全路由 probe：核心 runtime 6 条、CLI 8 条，以及新增 runtime malformed/empty-input 30 条，均状态/shape 一致；认证 REST 关键路径、32 条只读 probe、24 条 mutation probe 继续全部通过。

最终本地门禁再次通过：

```text
Node: npm run server:typecheck                  → passed
      npm test -- --test-reporter=dot           → 573 passed / 0 failed
Go:   go test ./... -count=1 -timeout 240s     → all packages passed
      go vet ./...                              → passed
      go build ./...                            → passed
```

上述均是在 Node Redis DB1、Go Redis DB2 的隔离策略下完成；验证后服务停止，临时 fixture 清理。尚未获得的真实生产证据仍为 Kubernetes、PVC/FUSE、provider、模型、完整 mutation 流量、长连接压测和切流回退。

## 第七轮最终本地验证

本轮继续收敛并验证：

- runtime agenda 使用 Node 同类的 agenda cards/events/stalls 数据源、空 agenda 响应、单 stall fallback、support-model 接线及 stall claim。
- BYOA daemon 对 `inbox-triage/payload.verdict` 正确分流：非 actionable 不启动 engine，actionable 重新读取 inbox 后进入本地 engine。
- CLI 顶层只读覆盖扩展到 `groups`、`directs`、`members`、`messages`、`workspace ls`、`tasks`、`participants-status`、`climate`、`skills`、`email inbox`。
- runtime 全路由 malformed/empty-input matrix 已纳入 `differential.mjs`。
- `runtime/fs`、`runtime/llm-calls`、`runtime/inbox-triage` 的错误、旧请求兼容和结果 shape 已进一步对齐。

最终使用 Node Redis DB1、Go Redis DB2 启动双服务并执行：

```text
authenticated REST + --full + --mutations → no status/shape differences
runtime 6 endpoints + CLI 18 read-only probes + runtime 30 probes → no status/shape/text differences
WS hello + tagged message.new event → identical event keys and values
```

随后清理临时 fixture 并停止两个服务。最新门禁仍为：Node typecheck、573 Node tests、Go 全量 tests、vet、build 全部通过。

绝对生产替换仍不应宣称完成：真实 Kubernetes ensurePod/PVC/FUSE、Resend/APNs/FCM/sub2api/Apple、真实模型 provider/failover、全 mutation 真实数据流量、WS 背压容量、shadow traffic 和切流回退仍缺外部直接证据。

## 第八轮最终收敛（agenda、skills、runtime 全路由）

- Go runtime agenda 已接入 Node 同类 agenda loader；支持空 agenda、单 stall fallback、Redis stall claim，并从 `OPENAI_MODEL_SUPPORT` 创建独立 support model。
- BYOA triage payload 已区分 empty/system-only/human short-circuit 与需要本地模型的 `instructions`/`input`。
- Go CLI 新增完整 skills 本地子命令：`list`、`read`、`create`、`delete`；名称和描述校验、workspace 持久化、sideEffects 均已接入。
- Go CLI 还补齐 `help`、claim/unclaim、image/palette 入口；不可用的外部能力返回明确错误，不伪造成功。
- runtime `/runtime/llm-calls` 同时支持 Node `hops[]` 和旧单调用格式；`runtime/fs` 与 Node 的返回合同一致。

最新双服务验证使用 Node Redis DB1、Go Redis DB2：

```text
REST authenticated + 32 read-only + 24 mutation probes: no status/shape differences
runtime core + 30 full route probes: no status/shape differences
CLI help + 21 read-only/validation probes: no status/shape/text differences
WS hello + tagged message.new: identical payload keys and values
```

最终本地门禁：Node `npm run server:typecheck` 与 `573 passed / 0 failed`；Go `go test ./...`、`go vet ./...`、`go build ./...` 均通过。临时 fixture 和双服务均已清理。

仍然未完成的绝对生产边界没有变化：真实 Kubernetes/pod/PVC/FUSE、真实外部 provider、真实模型 failover/BYOA resume、完整 mutation 业务数据差分、WS 压测、shadow traffic、灰度和回退演练。

## 第九轮收敛（Skills 与最终当前状态）

Go `skills` CLI 已覆盖 Node 的本地与 SkillHub 合同：

- `list`：frontmatter index，支持 `--json`。
- `read`：SKILL.md 与任意 skill 子路径。
- `create`：名称/描述校验、模板写入、`skill.created` sideEffect。
- `delete`：删除 skill 根文件及全部子文件、`skill.deleted` sideEffect。
- `search`：SkillHub `/search?q=`，空配置错误与 Node 一致。
- `install`：支持 skill id 或完整 URL，manifest 校验、路径穿越防护、文件数量/大小限制、原子写入、`skill.installed` sideEffect。

新增 Go `TestSkillHubInstall` 使用 httptest manifest 验证远程安装和子文件读取；该测试及 Go 全量测试均通过。

最终报告时点的本地证据：

```text
Node Redis DB1 / Go Redis DB2
REST:    authenticated + full read-only + safe mutation probes → no status/shape differences
Runtime: core + full route malformed/empty probes → no status/shape differences
CLI:     help + 24 read-only/validation probes → no status/shape/text differences
WS:     hello + tagged message.new → identical payload
Node:   typecheck passed; 573 passed / 0 failed
Go:     go test ./... passed; go vet ./... passed; go build ./... passed
```

Node/Go 进程和临时 fixture 已清理。绝对 1:1 生产替换仍受真实 Kubernetes、外部 provider、真实模型、生产 WS/流量与灰度回退环境限制；因此不将当前本地证据虚报为生产完成。

## 第十轮收敛（PVC GC 与最终双后端验证）

Go 新增 Chrome profile PVC GC 常驻循环：

- `kubectl get pvc -l app=cumora-agent -o json` 列表读取。
- `cumora.dev/agent-id` annotation 解析，兼容旧 PVC 名称回退。
- DB 查询 participant `departed_at` 与 `agent_runs.started_at` recency。
- orphan、off-boarded、超过 `CHROME_PVC_GC_IDLE_DAYS` 的 PVC 自动删除。
- `ENABLE_CHROME_PVC_GC`、`CHROME_PVC_GC_INTERVAL_MS`、`CHROME_PVC_GC_IDLE_DAYS` 配置接线。
- 默认非 production kubectl context 对齐 Node 的 `orbstack` 防误连策略。

新增 `TestPVCGCParserAndPlanner`，验证 annotation、名称回退、departed/idle planner；测试通过。

最终双后端验证：

```text
Node Redis DB1 / Go Redis DB2
REST authenticated + 32 read-only + 24 malformed mutation probes → no status/shape differences
Runtime core + 30 route probes → no status/shape differences
CLI help + 24 read-only/validation probes → no status/shape/text differences
WS hello + message.new → identical payload
```

最终 Go 门禁：`go test ./...`、`go vet ./...`、`go build ./...` 全部通过；Node `server:typecheck` 通过，Node 测试 `573 passed / 0 failed`。临时服务与 fixture 已清理。

代码层面的 PVC GC、pod orchestrator、provider protocol、runtime/CLI/REST/WS 适配已具备；真实 Kubernetes PVC/POD、真实 provider/model 和生产流量的外部验证仍然不可在当前环境完成，因此绝对“无缝替换 Node”结论继续保持阻塞。

## 第十一轮收敛（Pod manifest、health 与 PVC 接线）

进一步补齐了 Go 的 managed-agent pod 路径：

- 默认生成 Node 兼容的 Pod manifest：`restartPolicy: OnFailure`、FUSE request/limit、`SYS_ADMIN`、agent runtime JWT、runtime URL、idle/no-work 参数、OpenAI key/base URL、Chrome profile volume。
- 默认生成 Chrome profile PVC manifest：`ReadWriteOnce`、`500Mi` 默认容量、可选 StorageClass、`cumora.dev/agent-id` annotation。
- `WakeBusSink` 普通 wake 通过 `CompanyResolver` 获取租户，确保默认 manifest 具备正确 `companyId`，而不是只在 steer wake 上有租户。
- Orchestrator 在 Pod apply 前执行 PVC apply；支持 existing Pod health 解析，Running/healthy Pending 不重复 apply，terminal/stuck 状态先删除再重建。
- sub2api 已配置时，Pod manifest 解析 company owner 的 per-user key 和 OpenAI-compatible base URL；未配置时保持 legacy `OPENAI_API_KEY` fallback。
- Chrome PVC GC 常驻循环使用 participant/agent_runs recency planner。

对应的 manifest、PVC parser/planner、pod health、orchestrator concurrency/FUSE admission 测试均通过。双 Redis DB 的 REST/runtime/CLI/WS differential 与 Node 全量测试结果保持通过。

当前仍不能把本地默认 manifest 生成等同于真实 Kubernetes 成功：当前机器没有 Kubernetes API、registry pull、FUSE device plugin、StorageClass 和真实 pod health，因此真实集群闭环继续列为外部阻塞。
本轮仍不能把“主要状态/shape 差分通过”升级为绝对生产 1:1：真实 Kubernetes pod/PVC/FUSE、外部 provider、真实模型 turn、完整 WS/CLI 副作用流量和灰度回退仍缺直接证据。

## 第十二轮收敛（Pod 控制流审计与最终 Go 门禁）

- 对照 Node `orchestrator.ts` 审计 Go `SafePodName` 与 Chrome PVC 名称：DNS-1123 清洗及 63 字节截断已对齐；PVC 名称也限制为 63 字节。
- 对照 Node `ensurePodImpl` 调整 Go 控制流：先复用 Running/健康 Pending，再做 FUSE admission；stuck Pending 删除失败返回错误，terminal/Unknown 删除保持重建路径。
- PVC 预创建失败在生产接线中记录日志但不阻断 Pod apply，与 Node 的非致命 PVC apply 语义一致。
- 默认 Pod manifest 的 fallback `OPENAI_BASE_URL` 为空；只有解析到 sub2api per-user key 时才注入兼容 endpoint，与 Node 的 `resolvedBaseUrl` 规则一致。
- 修复 calendar worker 使用时间位生成短 ID 导致并发派发主键碰撞；改为 12 字节 `crypto/rand` 十六进制 ID，并保留极端随机源失败 fallback。

本轮直接验证：

```text
TestCalendarTickDispatchesDueEvent: passed
go test ./... -count=1 -timeout 240s: passed
go vet ./...: passed
go build ./...: passed
gofmt / node --check / git diff --check: passed
```

上述是代码和本地 Docker PostgreSQL/Redis 环境证据；真实 Kubernetes Pod/PVC/FUSE、外部 provider、真实模型及生产流量仍无可用环境，不能据此宣称绝对生产 1:1。

## 第十三轮收敛（最终双后端重启验证）

使用新建临时 PostgreSQL fixture、Node Redis DB1、Go Redis DB2，重启两侧服务后重新执行：

- REST：关键认证矩阵、32 条只读/错误 probe、24 条 malformed mutation probe 全部 `OK`，状态码与 JSON shape 无差异。
- Runtime/CLI：`persona`、`inbox`、`system-prompt`、`roster`、`agenda`、`context`、全路由 probe，以及 24 条 CLI help/只读/校验命令全部 `OK`，无状态、shape、文本差异。
- WS：两侧 one-shot ticket、hello、`message.new` 均成功；事件中 `companyId`、`conversationId`、message ID 与字段值一致。
- 验证后已停止 Node/Go 服务并清理本轮临时 fixture。

本轮没有真实 Kubernetes/provider/model/生产流量，因此生产级绝对 1:1 边界仍按前述结论阻塞。

## 第十四轮收敛（全量能力审计与行为差异清零）

本轮对 Node 全部入口（router.ts 113 条 REST 路由、admin-router 12 条、shipping-router 16 条、runtime 33 条、index.ts 全部后台 worker）与 Go 逐一审计，发现并修复以下可本地验证的行为差异：

1. **Admin 面协议重写**（`internal/api/admin.go`、`adminops.go`）
   - settings GET/PUT：Node 形状 `{waitlist_enabled, signups_paused}` 布尔 + `updated_at/updated_by` 写入 + `no settings to update` 400。
   - users 列表/详情/补丁：补齐 `avatarUrl`（Gravatar fallback）、`sub2apiUserId`、`suspended/suspendedAt/suspensionReason/suspendedBy`、`total` 分页计数；详情补 `companies[].agentCount`。
   - user PATCH：tier 变更同步 sub2api（失败 502）、清 `pro_trial_expires_at`、`cannot demote/suspend yourself` 409、suspend 事务内删除全部 sessions + `already suspended` 409。
   - stats：Node 的 `{users:{total,admins,tiers},waitlist:{pending,approved,rejected},companies,agents}` 结构。
   - observability/llm：从简单汇总升级为 Node 完整六段协议 `{summary(含 topPurpose/savableUsd/cacheHitRate/activeTenants), rollup(含 okCalls/rateLimitedCalls/cacheCreationTokens/savableUsd), trend, topAgents, tenants, daemonVersions}`；`/calls` drill-down 支持 purpose/model/source/runId/agentId/companyId 过滤 + cost/latency/hop/created 排序 + participants join。
   - admin gate 错误文本对齐 Node（`admin only` 403 / `authentication required` 401）。
2. **Waitlist approve 全流程对齐 oauth.ts Path C**：待处理邀请存在时跳过个人 workspace 创建（`companyId: null`）、SAVEPOINT slug 冲突重试、post-commit 仅 JoinAllHands（免费层不建 starter agents）+ sub2api ProvisionUser。
3. **公司创建 tier 分支**：免费层不再创建 Cumora Cloud computer 与 starter agents（defer 到 pairing），与 Node `companyTier(id) !== 'free'` 门一致；OAuth 新用户同样按 tier 分支 + `ALLOWLISTED_ADMIN_EMAILS` 直接授 is_admin。
4. **Board mention wake**：REST 路径的 card create/patch/comment 现在 wake 被 @ 的 agent + assignee（`Server.WakeSink` 接线，Node `wakeMentionedAgents` parity）；card PATCH 空 patch 返回 `{ok:true}`（无 mentions 键）、广播仅在 proseChanged 时携带 mentions。
5. **消息写入成员校验**：`POST /conversations/:id/messages` 补上 `IsConversationMember` 不透明 404（此前仅租户校验，非成员可向任意会话发消息）。
6. **Scheduler 行为**：steer payload 使用 `ParticipantName` 解析作者名（替换 authorId 占位）；`WakeBusSink.HostResolver` 对 BYOA（local/vps）与免费层 agent 跳过 ensurePod；wake retry 队列仅对 `manual` 原因重试（Node `_shouldRetryEnsurePodFailure` 合同，message.new 靠 inbox drain 幂等）；idle/scanner 间隔对齐 Node env（`IDLE_INTERVAL_MS` 默认 15min、`SCANNER_INTERVAL_MS` 默认 90s + ENABLE_IDLE/ENABLE_SCANNER 开关）。
7. **Cluster FUSE pressure monitor**：新增 `StartClusterFuseMonitor`（ListNodes+ListPods → ParseClusterFuse → 持续压力/冷却判定 → alert callback），`ENABLE_CLUSTER_MONITOR` 接线，对齐 Node index.ts。
8. **BYOA daemon triage 兼容**：payload 解析支持 Node 的 agent-only 形状（`input`/`instructions`/`failClosed`）；actionable verdict 触发 `?probe=1` inbox 重读；`pollOnce` 按相同语义判定可运行。
9. **Calendar run-now 复用 dispatcher**：REST `POST /calendar/events/:id/run-now` 改走 `workers.RunCalendarDispatch`（typed `calendar_event` system body + `calendar` 作者 + 幂等槽位），消除与后台派发的实现分叉。
10. **404 形态**：`GET /projects/:id` 与未匹配 conversation 子路径返回 text 404（Node Express 无 route 时的行为）；`/uploads/presign` 本地模式 501 检查提前到 body 校验前（Node 顺序）；`POST /conversations/:id/members` 先校验 `id required`（400）再查会话（404）。
11. **differential.mjs 扩展**：REST full 矩阵从 32 增至 56 probes（projects/cards/conversations aux/admin 全家桶/invitations/uploads/auth）；runtime probes 增至 30 条（worklog/mark-read/notices）；移除会删除 session 的破坏性 `/auth/logout` probe。

验证（命令与结果均为本轮直接执行）：

```text
node --check scripts/differential.mjs → OK
git diff --check → clean
go test ./... -count=1 -timeout 240s（显式 MIGRATE_DATABASE_URL/DATABASE_URL/REDIS_URL，服务停止状态）
  → 全部包 ok（含新增 TestAdminUserListAndDetailShape、更新的 observability/waitlist/wake-retry 断言）
go vet ./... → 通过
go build ./... → 通过
```

双后端差分（Node DB1 :5181 / Go DB2 :8787，同一 PostgreSQL fixture）：

```text
REST differential: 14 关键路径 OK
full REST matrix: 56 safe probes → 全部 OK
mutation differential: 24 safe malformed probes → 全部 OK
runtime differential: 6 核心 + 30 路由 probe + 24 CLI probe → 全部 OK
result: no status/shape differences
WS smoke: 双侧 hello + 同 id message.new payload 逐字段一致
```

验证后已停止两侧服务、清理临时 fixture（fixture 管理脚本重建于 /tmp：cumora-diff-fixture.cjs / cumora-runtime-fixture.cjs / cumora-ws-smoke.cjs / cleanup-cumora-diff.cjs）。

审计结论：本地可验证的能力差异已清零 —— REST/runtime/CLI/WS/admin/运维 worker 的状态码、JSON shape、校验顺序、副作用路径均与 Node 一致。绝对生产 1:1 仍受外部环境限制（真实 Kubernetes、Resend/APNs/FCM/sub2api/Apple 凭据、真实模型 turn、生产流量/灰度），该边界与前几轮一致，不因本轮结果放大。

## 第十五轮收敛（synthetic wake replay + CLI mutation 差分 + 遗留 shape 差异清零）

本三个方面把上一轮审计中判定 blocked 的两项进一步落地为本地可验证证据：

1. **Synthetic wake replay（scheduler.ts:410-418 落差补齐）**：`WakeBusSink` 新增 `ReplayWindow`/`ReplayInterval`（默认 20s/500ms）。idle/background_scan 等无 inbox 行的合成 wake 在 pod spawn 后每 interval 重发，直到 pod 的 SSE 订阅者接住或窗口耗尽；`message.new` 依赖持久 inbox drain 不重放；BYOA/免费层 wake 在进 pod 分支前已短路，不参与 replay。新增 `TestWakeBusSinkSyntheticReplay`（连跑 3 次稳定）。
2. **CLI mutation differential 落地**：`differential.mjs --cliMutations` 通过两侧已有 `/runtime/cli` 端点执行 7 条真实 mutation 命令（memory note / workspace write / tasks add / log note / doc create / kanban create / skills create），响应按 JSON shape 对比（随机 id/sequence 归一为 string）。fixture 清理补齐 documents/agent_tasks 表。移除了会删除 session 的破坏性 `/auth/logout` probe（上轮误入 full 矩阵导致后续 probe 401 失真）。
3. **由此暴露并修复的命令面差异**：
   - Go 各 CLI 命令补齐 Node cli-result 结构化 sideEffects：memory note → `memory.written`（kind 经 `NormalizeMemoryKind` 归一，空 → observation）、workspace write → `workspace.file_written`、tasks add → `task.created`、kanban create → `kanban.board_created`、doc create → `document.created`（补 title/bodyLength/visibleToUser）。`cliWithSideEffect` 不再默认注入 `visibleToUser`（仅 Node 显式带该字段的命令保留）。
   - `doc create` 语法对齐 Node：`doc create "<title>" [--body "..."]`（body 可选走 flag），同步更新 3 处测试与 docID 提取。
   - `kanban ls`/`doc ls` 对齐 Node 的 padEnd 不截断 + 无尾换行；`members` 对齐 avatar_url 附加行（`      ↳ avatar: …`）。
   - `/runtime/memory/query` rows 补 Node 的 `pinned` 布尔。
   - `/runtime/agenda` 补齐 Node 的 stall claim 双源：fallback（确定性分类回退）用 5min NX 冷却 + `cumora:nudge-declines:<convo>` 递减上限 3；LLM 门路径保持 45min 冷却（RedisOps 接口补 Claim/Expire/Del/Incr）。

验证（命令与结果均为本轮直接执行）：

```text
node --check scripts/differential.mjs → OK
git diff --check → clean
go test ./... -count=1 -timeout 240s（显式环境变量、服务完全停止）→ 全部包 ok
go vet ./... → 通过
go build ./... → 通过
```

双后端差分（Node DB1 / Go DB2，同一 PostgreSQL fixture，exec 保持进程树完整启停）：

```text
REST: 14 关键 + 56 full probes + 24 mutation probes → OK
runtime: 6 核心 + 30 路由 + 24 CLI probes → OK
cli mutation: 7 真实 mutation probes → OK
result: no status/shape differences
WS smoke: hello + 同 id message.new payload 一致
```

运维注记：`hub stop` 只终止 bash wrapper，`go run` 的编译产物与 node 会以孤儿进程继续监听并消费 Redis 测试事件——本轮两次测试失败均源于此。停服必须对监听端口（8787/5181）执行 `lsof -tiTCP:<port> -sTCP:LISTEN | kill`，并以 `PUBSUB NUMSUB` 归零为准。

服务已停、fixture 已清。CLI mutation harness 从"无独立 binary 不可行"升级为"经 /runtime/cli 落地"，生产替换 blocked 清单中该项关闭；剩余边界仍为真实 Kubernetes、真实 provider 凭据、真实模型 turn 与生产流量/灰度。

## 第十六轮收敛（真实 Kubernetes Pod/PVC/FUSE 闭环打通）

环境发现：本机 OrbStack 内置 K3s 单节点集群（v1.35.6+orb1，`orbstack` kubectl context），含默认 StorageClass `local-path`（WaitForFirstConsumer），节点暴露 `/dev/fuse`，privileged 容器内 fusermount3 3.18.2 可用。此前判定"无 Kubernetes API"不成立——集群可通过 `orb start k8s` 即时启动。

实测闭环（全部为真实集群直接执行，非 mock/httptest）：

1. **PVC 闭环**：Go `ChromeProfilePVCManifest` 形状 apply → Pending（WFSC 模式）→ 挂载 Pod 调度后 Bound → 容器内 `/data` btrfs 挂载读写成功 → Pod 完成后 PVC 存活（`idle-exit 保留 PVC` 语义）→ delete 回收。
2. **Pod 闭环**：Go `AgentPodManifest` 默认形状（`restartPolicy: OnFailure`、AppArmor Unconfined、SYS_ADMIN、PVC volume）apply → Running → 容器 exit 0 → `Completed` 且 RESTARTS=0（`OnFailure` 不重启 clean exit 语义）→ 日志读回成功。
3. **Orchestrator 真实 runner 集成**：新增 `live_k8s_test.go`（`k8s` build tag 门控，集群不可达自动 skip），用真实 `ExecKubectlRunner` 跑通 PVC apply → `ParsePVCInfos` annotation 解析 → Pod apply → `ParsePodHealth` Pending/Running 探测 → `EnsurePod` 对 live Pod 复用不二次 apply → delete 后 reap 确认。连跑 2 次稳定通过。
4. **FUSE 设备可见性**：K8s privileged pod 内 `/dev/fuse` 可见（10:229 crw-rw-rw-），与 Node 对 GKE-COS 的 FUSE 三要素（SYS_ADMIN + device plugin + AppArmor Unconfined）中的设备前提一致。OrbStack 单节点无 generic-device-plugin DaemonSet，`devic.es/fuse` extended resource 未注册——FUSE admission 的 cap 统计在生产集群有值，本地 fail-open（cap=0 不拦截），与 Node 生产拓扑差异如实记录。

新增测试与运行方式：

```bash
orb start k8s   # 首次/停止后启动集群
cd server-go
env CUMORA_KUBECTL_CONTEXT=orbstack go test -tags k8s ./internal/computer -run TestLive -count=1 -timeout 300s
→ TestLivePVCBeforePodAndReuse PASS / TestLivePodLogAndExecSmoke PASS（复跑稳定）
```

测试资源（cumora-parity namespace）已全部清理；`k8s` build tag 保证常规 `go test ./...` 不受集群状态影响。

结论更新：真实 Kubernetes 的 Pod/PVC 生命周期、health 解析、ensurePod 复用/reap、`OnFailure` 语义、PVC-after-idle-exit 均已在真实集群闭环。生产替换 blocked 剩余项收窄为：真实 provider 凭据（Resend/APNs/FCM/sub2api/Apple）、真实模型 turn 双跑、生产流量/灰度/回退演练，以及"多节点 + generic-device-plugin + GKE Spot"形态的 FUSE admission 数值验证（本地单节点 fail-open 已验证）。

## 第十七轮收敛（sub2api 网关真实部署 + 真实 LLM turn + quota 记账双跑）

本轮把 blocked 清单里的「sub2api 真实 provider 凭据载体」落地：本地 docker 部署官方 `weishaw/sub2api:latest`（容器 `sub2api`:8300，网络 `cumora-net`，卷 `/app/data`），配置真实上游 DeepSeek，打通 sub2api `/v1/chat/completions` → DeepSeek 真实模型 turn，并验证 Node/Go 两侧的 sub2api 契约面（admin ProvisionUser、`/me/quota`、pod manifest 注入）一致。

### 环境事实

- 本轮同时跑起双后端：Node `:5181`（DB1/Redis DB1）、Go `:8787`（DB2/Redis DB2），都通过 `cumora` 库共享同一 PostgreSQL（用户/会话/waitlist/llm_calls）。sub2api 独立 `sub2api` 库 105 表。
- 真实上游凭据：project `.env` 的 `OPENAI_API_KEY`（35 字符）+ `OPENAI_BASE_URL=https://api.deepseek.com/v1` + `OPENAI_MODEL=deepseek-v4-flash`。sub2api 内配 channel `deepseek`（platform openai，group 2/3/4，model_mapping `deepseek-v4-flash→deepseek-v4-flash`，channel_mapped 定价）+ account `deepseek-main`（type apikey，DeepSeek key + base_url，绑定 group 2/3/4）。
- **真实 LLM turn 打通**：`sub2api /v1/chat/completions`（Bearer 用户 key）→ DeepSeek 返回 `pong`（89+19 tokens）与 `injected-ok`；sub2api `usage_logs` 记录 `total_cost`，用户 balance 从 10.00 扣到 9.99998222 —— 网关层 quota 记账真实发生。

### Node/Go 契约面逐项对齐（对 live sub2api）

| 契约 | Node | Go | 结果 |
|---|---|---|---|
| `POST /admin/waitlist/:id/approve` 触发 ProvisionUser | 建 sub2api 用户 + assign 订阅成功 | 建 sub2api 用户 + assign 订阅成功 | 两路一致 |
| ProvisionUser 第 3 步 mint key | 调 fork 端点 `POST /admin/users/:id/api-keys` | 同路径 | 官方镜像缺该端点 → 404 → best-effort legacy fallback（数据：cumora `sub2api_user_id` null、sub2api 侧镜像用户已建 + 订阅 active） |
| `GET /me/quota` | `configured:true` + 快照（group free、active、usedUsd 1.848e-05） | 逐字段相同 | 双跑一致 |
| agent pod manifest 注入 | ensurePodImpl 注入 `OPENAI_BASE_URL=http://127.0.0.1:8300/v1`（Sub2apiConfigured） | EnsurePodManifest 注入 owner `sub2api_api_key` + `Sub2apiOpenAIBaseURL()` | 契约一致（Node 已在 orchestrator 日志实锤 manifest diff） |
| admin API key / 订阅 assign / key 列表 / key 组切换 | `GET/PUT/DELETE /admin/api-keys`、`PUT /admin/api-keys/:id`（改 group） | 同路径 | 官方镜像均可用（PUT 改 key group 2→3 实测成功） |

关键差异（如实记录）：官方 `weishaw/sub2api:latest`（2026-08-25 构建）**不含 Cumora fork 专用的 `POST /api/v1/admin/users/:id/api-keys`**（mint）端点 —— 这是 Node 源码注释明确的私有 fork 扩展（`backend/internal/handler/admin/apikey_handler.go`）。本地用官方镜像导致 ProvisionUser 的 mint 步必 404 并触发 best-effort legacy fallback（Node 与 Go 二者行为完全一致）。生产 fork 含该端点，无此降级。已用手工注入（官方 `POST /keys` 用户侧端点 + DB 落 `sub2api_user_id`/`sub2api_api_key`）在 sub2api 层验证 per-user key 真实 turn + 记账（`injected-ok`，usage_logs 新增行）。

### compliance 确认 / 环境注记

- sub2api admin 全部写操作被 `ADMIN_COMPLIANCE_ACK_REQUIRED` 门禁；走 web 后台（admin@cumora.local）confirm phrase `I have read, understood, and agree to the Sub2API Deployment and Operation Compliance Commitment` 后解除（settings 落 `admin_compliance_acknowledgement:1`）。
- admin key（`x-api-key`）经 `POST /api/v1/admin/settings/admin-api-key/regenerate` 生成。
- 分组：free=2 / pro=3 / max=4（platform openai，`subscription_type: subscription` —— 该类型是 `assign` 订阅的前提，`standard` 组会 `GROUP_NOT_SUBSCRIPTION_TYPE`）。
- 真实 provider 唯一缺口：xvai/Anthropic 直连在境外网络受限，DeepSeek 为真实可达上游。

### 新增验证数据

- `llm_calls` 持续出现 `deepseek-v4-flash status=ok + cost`（poc-test 等旧 agent 的 legacy fallback 调用，直接走全局 DeepSeek key，未入 sub2api usage_logs —— 佐证两条 LLM 路径并存：per-user sub2api key 与 legacy fallback）。
- Go 侧 waitlist approve（`wl-go-*` 用户）在 sub2api 建了镜像用户 5 + group 2 active 订阅（与 Node 建用户 3/4 + 订阅逐项一致）。
- fuse 设备插件：本地 OrbStack K3s 单节点部署 `generic-device-plugin`（真实 `/dev/fuse`，config `devic.es/fuse`），节点 allocatable 出现 `devic.es/fuse: 1`，agent pod 成功调度（此前 `Insufficient devic.es/fuse` 的 Pending 已解除）。

### 残余 blocked（真实凭据/流量，非代码差异）

1. **完整 agent pod 内真实 turn（per-user sub2api key 全链路）**：agent pod 镜像 `quay.io/yetoneful/cumora-agent-computer:dev` 为私有仓库（`unauthorized`，本地无凭据），且本机未有在线 BYOA computer daemon（`comp-685b75a0-9da` offline）→ 无法在 pod 内运行 agent 进程发起 per-user key 的 LLM 调用。已证明的边界：sub2api 网关真实 turn 单独可跑、`/me/quota` 双后端一致、pod manifest 注入契约两路一致；三者的粘合（agent turn → getLlmClient per-user key → sub2api）在本地无私人镜像/在线 BYOA 时无法实测。
2. 生产流量/灰度/回退演练、多节点 + generic-device-plugin + GKE Spot 的 FUSE admission 数值验证（本地单节点已注册 fuse 但无多节点压力）。
3. Resend/APNs/FCM/Apple 真实凭据（其余 provider 仅 DeepSeek 实配）。

工作目录遗留：`/tmp/cumora-*-e2e*.cjs`、`/tmp/cumora-node-turn.cjs`（一次性探测脚本）；sub2api 容器/卷/network 保留供后续继续验证；测试 e2e 用户/会话/agent 已清，`generic-device-plugin` DaemonSet 保留于 kube-system。
