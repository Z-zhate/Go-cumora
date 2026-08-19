# Go 迁移 — Final Handoff (dev_go)

> 基准：`dev_go` @ `96fcca0`（已推送至 `origin/dev_go`）
> 生成时间：当前会话（本轮新增 agents/observability、shipping evidence 回归、主 WS 文档合流、邀请撤销幂等、邀请 token_hash schema 对齐已并入下述摘要）
> 对应方案：`docs/GO_MIGRATION.md` §11（阶段 0-5）、`docs/GO_POC.md`

## 当前状态

- **分支**：`dev_go` 为主工作分支；工作目录 `/home/cuczhangyi/workspace/go-cumora-dev_go`
- **验证**：`GOTOOLCHAIN=auto go test ./...` 全绿（9 包：agent / api / document / infra / presence / runtime / workers / internal/computer / cmd/documents）；`go vet` 干净（需 `GOTOOLCHAIN=auto` 以满足 `>=1.25.7`）
- **外部依赖**：PG `192.168.10.241:5432` / Redis `192.168.10.241:6379`；集成测试当前以真实 PG/Redis 的 API smoke + 全量 Go 包回归通过，Node 侧 20+ 集成双跑仍待补齐
- **铁律**：所有写操作使用绝对路径 `/home/cuczhangyi/workspace/go-cumora-dev_go/...`；每步 `commit + push`

## 已完成

- **阶段 0-2**：PoC 双轨（ygo v1.16 12/12、Responses 5/5）、数据层（61 表/174 索引）、Redis 封装（seen/hold/claim/rate）、最小闭环与回合契约（三闸门、scheduler、agenda/stall-nudge、指纹幂等/turn-status/steering 等）已在历史 handoff 中归档
- **阶段 3 本轮增量**：
  - REST：`companies/projects/invitations`（公司创建/slug 重试、项目生命周期；`DELETE /companies/:id/invitations/:inviteId` 幂等撤销；公开 `GET /invitations/:token` 与 `POST /invitations/:token/accept`），`me/account`（软删除哨兵 `deleted+<id>@cumora.invalid` + 会话清扫）、`me/quota`（tier echo）、`auth` OAuth 公开入口（`start/callback/apple` 占位 503/302）、`polls`（创建/投票/关闭，经共享核心 `agent.Poll*`）、`documents`（详情/更新/删除 + 事件）、`boards/columns`（CRUD + position）、`calendar`（PATCH/run-now/dispatch 历史 + 隐私门）、会话辅助（title/direct/pin/mute/members/leave/typing）、`search`（四桶 + LIKE 转义）、`uploads`（本地 25MiB + MIME allowlist + nosniff/attachment + presign/refresh-url）、`auth` 扩展（`/me/preferences`、`POST /auth/logout`、`GET /auth/me`、`/auth/ws-ticket` 60s 一次性）、`admin`（me/settings/users/stats，withAuth+requireAdmin）、`cards` 全局（`boardUpdatedAt` 修正 + board/column/card 信封）
  - Agents / BYOA：新增 `POST /agents`、`PUT|DELETE /agents/:id`、`POST /agents/:id/rehire`、`POST /agents/:id/avatar/generate` 的明确未配置错误，以及 observability `runs/events/triage/llm-spend` 读路径（devtools 门禁 + 小步上限）；结合 `internal/computer/registry.go` 的 pairing/device/runtime-token、autonomy、`coordinator.go` 的 debounce/coalescing/semaphore/pacer/cooldown 和 `orchestrator.go` 的 in-flight ensurePod/FuseAdmission；新增 `internal/computer/*.go` 的本地单元测试
  - Devtools / 邀请：新增 `GET /devtools/capabilities`、`GET /devtools/agent-workspace`、`GET /devtools/agent-workspace/file`（本地直开 / 生产 owner-admin + `x-cumora-dev-mode`）；公开邀请使用 `sha256 + base64url` 哈希、`FOR UPDATE` 单次消费、邮箱约束、成员/participant 镜像与 410 状态；公司邀请创建/列表使用 `company_invitations.token_hash` schema（含 note/maxUses）
  - Shipping / WS 平台：`/shipping/overview`、`/shipping/features` 创建/详情/patch、状态 transition、invariants、verification evidence 状态、release 创建与 approve/start/succeed/fail/rollback 动作、friction list/create/patch、regressions create/patch 已落地；feature detail 使用 JSON 聚合返回六类证据集合并写入既有 `shipping_*` 表，核心 contract/building/release evidence 门禁有 API smoke 覆盖。`GET /convene/:sessionId/transcript`、`POST|GET /conversations/:id/convene` 与 owner-only `peek/agent-chats` 同步保留；主 `/ws` 已合流文档 CRDT 帧和 Redis remote relay（含 16 频道 + 文档双归属）
  - 验证与质量：新增 REST/WS/BYOA/agents/shipping smoke 覆盖；`GOTOOLCHAIN=auto go test ./...` 全绿（11 包）与 `GOTOOLCHAIN=auto go vet ./...` 干净

## 已知缺口 / 下一步

- **Agents / observability**：agent CRUD/rehire 与 runs/events/triage/llm-spend 最小读路径已落地；头像生成仍是明确 `503 avatar generation not configured`，完整图像账本/模型调用需配置真实 provider
- **WS**：主连接已合流文档 CRDT 帧和 Redis remote relay；`ws.ts` 其余消息/typing/presence 事件状态机与更细订阅缓存/跨副本去重仍待补齐
- **平台**：shipping 核心生命周期已落地；剩余 shipping 的 maintenance worker、production readback 全量约束与邮件 inbound/thread 仍待补齐；`devtools` observability 已有最小读路径

## 使用

```bash
cd /home/cuczhangyi/workspace/go-cumora-dev_go/server-go
GOTOOLCHAIN=auto go test ./...
GOTOOLCHAIN=auto go vet ./...
```

## 历史 handoff

- `docs/GO_HANDOFF.md` 为阶段 3 中途快照，本文件为当前分支的最终交付快照；两者以 `GO_MIGRATION.md` §11 为对齐锚点
