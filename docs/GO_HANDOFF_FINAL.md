# Go 迁移 — Final Handoff (dev_go)

> 基准：`dev_go` @ `4fc870a`（已推送至 `origin/dev_go`）
> 生成时间：当前会话（后续新增 computers/agents 里程碑已并入下述摘要）
> 对应方案：`docs/GO_MIGRATION.md` §11（阶段 0-5）、`docs/GO_POC.md`

## 当前状态

- **分支**：`dev_go` 为主工作分支；工作目录 `/home/cuczhangyi/workspace/go-cumora-dev_go`
- **验证**：`GOTOOLCHAIN=auto go test ./...` 全绿（9 包：agent / api / document / infra / presence / runtime / workers / internal/computer / cmd/documents）；`go vet` 干净（需 `GOTOOLCHAIN=auto` 以满足 `>=1.25.7`）
- **外部依赖**：PG `192.168.10.241:5432` / Redis `192.168.10.241:6379`；集成测试当前以真实 PG/Redis 的 API smoke + 全量 Go 包回归通过，Node 侧 20+ 集成双跑仍待补齐
- **铁律**：所有写操作使用绝对路径 `/home/cuczhangyi/workspace/go-cumora-dev_go/...`；每步 `commit + push`

## 已完成

- **阶段 0-2**：PoC 双轨（ygo v1.16 12/12、Responses 5/5）、数据层（61 表/174 索引）、Redis 封装（seen/hold/claim/rate）、最小闭环与回合契约（三闸门、scheduler、agenda/stall-nudge、指纹幂等/turn-status/steering 等）已在历史 handoff 中归档
- **阶段 3 本轮增量**：
  - REST：`companies/projects/invitations`（公司创建/slug 重试、项目生命周期）、`me/account`（软删除哨兵 `deleted+<id>@cumora.invalid` + 会话清扫）、`me/quota`（tier echo）、`auth` OAuth 公开入口（`start/callback/apple` 占位 503/302）、`polls`（创建/投票/关闭，经共享核心 `agent.Poll*`）、`documents`（详情/更新/删除 + 事件）、`boards/columns`（CRUD + position）、`calendar`（PATCH/run-now/dispatch 历史 + 隐私门）、会话辅助（title/direct/pin/mute/members/leave/typing）、`search`（四桶 + LIKE 转义）、`uploads`（本地 25MiB + MIME allowlist + nosniff/attachment + presign/refresh-url）、`auth` 扩展（`/me/preferences`、`POST /auth/logout`、`GET /auth/me`、`/auth/ws-ticket` 60s 一次性）、`admin`（me/settings/users/stats，withAuth+requireAdmin）、`cards` 全局（`boardUpdatedAt` 修正 + board/column/card 信封）
  - BYOA / agents 增量：`internal/computer/registry.go` 新增持久 pairing token / repair token / device token 解析 / heartbeat / revoke / agent host assignment / per-agent runtime JWT 链路；REST 暴露 `GET/POST /computers`、`POST /computers/pair`、`POST /computers/heartbeat`、`GET /computers/me/agents`、`POST /computers/:id/repair`、`DELETE /computers/:id`、`POST /agents/:id/computer`、`POST /agents/:id/runtime-token`、`GET|PUT /agents/:id/autonomy`、`GET /agents/autonomy`；公司创建同时补 `EnsureCloudComputer`
  - Devtools / 邀请：新增 `GET /devtools/capabilities`、`GET /devtools/agent-workspace`、`GET /devtools/agent-workspace/file`（本地直开 / 生产 owner-admin + `x-cumora-dev-mode`）；新增公开 `GET /invitations/:token` 预览与鉴权 `POST /invitations/:token/accept`，token 使用 `sha256 + base64url` 哈希、`FOR UPDATE` 单次消费、邮箱约束、成员/participant 镜像与 410 状态；修正公司邀请创建/列表使用现有 `company_invitations.token_hash` schema
  - BYOA 协调/编排：`internal/computer/coordinator.go` 落地 2.5s wake debounce/coalescing、busy rerun、6/8 大小脑 semaphore、500ms→8s AdaptivePacer、60s engine cooldown；`orchestrator.go` 落地按 agent key 的 in-flight ensurePod 去重、kubectl 并发上限、30s 超时与 90% FuseAdmission，并以 fake runner 测试边界
  - WS / 平台修补：`GET /convene/:sessionId/transcript` 已落地，按所属 conversation 成员做 opaque 404 门禁；`POST|GET /conversations/:id/convene` 已落地成员门禁、live session 创建/查询与 `cumora:convene` started 广播；`GET /peek/agent-chats` 与 `GET /peek/agent-chats/:id/messages` 已落地 owner-only + agent-only conversation 过滤，避免窥探普通私聊；主 `/ws` 已接入 `internal/document.Manager`：`doc.subscribe/unsubscribe/update/awareness` 与 `doc.sync/update/awareness/error` 帧复用同一 ticket-authenticated socket，复用 ygo 房间、PG snapshot+tail 持久化、origin echo 抑制与 60s grace；Redis `cumora:doc.update` / `cumora:doc.awareness` 事件在主 WS 侧应用 remote/awareness，避免重复持久化。16 频道扇出、一次性 ticket、hello、心跳与 2MiB/8MiB 背压保持

## 已知缺口 / 下一步

- **Agents 大域**：`/agents/:id` 更新/删除、`/agents/:id/avatar/generate`、`/agents/:id/rehire` 与 observability（runs / triage / llm-spend）仍未迁移
- **WS**：主连接已合流文档 CRDT 帧和 Redis remote relay；`ws.ts` 其余消息/typing/presence 事件状态机与更细订阅缓存/跨副本去重仍待补齐
- **平台**：`shipping` 全生命周期、邮件 inbound/thread 仍待补齐；`devtools` 仅剩 observability 面
- **验证**：`server/src/__integration__` 20+ 用例的 Go 侧全量回归；benchmarks 双跑与压测基线对照按方案 §8 执行

## 使用

```bash
cd /home/cuczhangyi/workspace/go-cumora-dev_go/server-go
GOTOOLCHAIN=auto go test ./...
GOTOOLCHAIN=auto go vet ./...
```

## 历史 handoff

- `docs/GO_HANDOFF.md` 为阶段 3 中途快照，本文件为当前分支的最终交付快照；两者以 `GO_MIGRATION.md` §11 为对齐锚点
