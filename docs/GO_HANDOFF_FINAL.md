# Go 迁移 — Final Handoff (dev_go)

> 基准：`dev_go` @ `fc5193c`（已推送至 `origin/dev_go`）
> 生成时间：2026-08-19T08:33+08:00（Go 全量回归 11 包全绿，`go vet` 干净；shipping production readback 已落地，基线已同步至 `fc5193c`）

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
  - Agents / BYOA：`POST /agents`、`PUT|DELETE /agents/:id`、`POST /agents/:id/rehire`、`POST /agents/:id/avatar/generate`（503 明错），observability `GET /agents/observability/runs|runs/:id/events|triage|llm-spend`（devtools 门禁），`GET|PUT /agents/:id/autonomy` + `GET /agents/autonomy`，`GET|POST /computers`、`POST /computers/pair|heartbeat`、`GET /computers/me/agents`、`POST /computers/:id/repair`、`DELETE /computers/:id`、`POST /agents/:id/computer|runtime-token`；`internal/computer/registry.go + daemon.go + coordinator.go + orchestrator.go`（2.5s debounce、busy rerun、6/8 semaphore、500ms→8s AdaptivePacer、60s cooldown、in-flight ensurePod、30s 超时、90% FuseAdmission）
  - Devtools / 邀请：新增 `GET /devtools/capabilities`、`GET /devtools/agent-workspace`、`GET /devtools/agent-workspace/file`（本地直开 / 生产 owner-admin + `x-cumora-dev-mode`）；公开邀请使用 `sha256 + base64url` 哈希、`FOR UPDATE` 单次消费、邮箱约束、成员/participant 镜像与 410 状态；公司邀请创建/列表使用 `company_invitations.token_hash` schema（含 note/maxUses）
  - Shipping / WS / 入站邮件：`/shipping/overview`、`/shipping/features` 创建/详情/patch、状态 transition、invariants、verification evidence 状态、release 创建与 approve/start/succeed/fail/**readback_pass|readback_fail**/rollback 动作、friction list/create/patch、regressions create/patch 已落地；feature detail 使用 JSON 聚合返回六类证据集合并写入既有 `shipping_*` 表，核心 contract/building/release evidence 门禁有 API smoke 覆盖。`readback_fail` 自动 promote 一条 critical friction（source='production-readback'、source_key='readback:<releaseId>'，重复 readback 通过 `occurrence_count` 累计而非重复行），并把 feature 状态回写为 `building`。`GET /convene/:sessionId/transcript`、`POST|GET /conversations/:id/convene` 与 owner-only `peek/agent-chats` 同步保留；主 `/ws` 已合流文档 CRDT 帧和 Redis remote relay（含 16 频道 + 文档双归属）；`POST /webhooks/email/inbound` 已完成全链：HMAC 门禁 → Message-ID 去重（预检 + 唯一索引竞态容忍）→ 收件人解析（participants.email + 人类 auth email 经 company_members）→ 发件人解析（agent → human → 合成 `external:<addr>`）→ In-Reply-To/References 线程化到 find-or-create `kind='email'` 会话 → 单事务落 `messages` + `email_messages`（direction='in'、transport_status='received'、auto_submitted、raw_size_bytes、html）→ `CH_MESSAGE_NEW` 唤醒；HTML-only 邮件降级 stripHtml；集成测试覆盖 401/503、首次投递、线程复用、唤醒事件公司作用域、去重重投与未知收件人 404

## 已知缺口 / 下一步（按 GO_MIGRATION 优先级）

- **WS 细节**：`ws.ts` 的 typing/presence 更细状态（多连接归并、订阅缓存、跨副本去重增强）
- **平台**：shipping `maintenance worker`、`devtools` 更细 observability 深页
- **BYOA/运维**：`daemon.ts`/`orchestrator.ts` 全量状态机与 `start*` workers 体系的逐项对齐
- 注：shipping `production readback` 已在本轮落地（`fc5193c`）。`TestShippingProductionReadback` 覆盖生产发布 succeed → `readback_due_at` 自动设置、feature → `watching`、409 闸门（pre-succeed / 空 evidence / 非 production env）、readback_fail 的 friction 上推 + building flip、重复 readback_fail 的 occurrence upsert、readback_pass 路径与开发环境的 readback 拒绝。

## 使用

```bash
cd /home/cuczhangyi/workspace/go-cumora-dev_go/server-go
GOTOOLCHAIN=auto go test ./...
GOTOOLCHAIN=auto go vet ./...
```

## 历史 handoff

- `docs/GO_HANDOFF.md` 为阶段 3 中途快照，本文件为当前分支的最终交付快照；两者以 `GO_MIGRATION.md` §11 为对齐锚点
