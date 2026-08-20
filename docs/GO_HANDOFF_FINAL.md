# Cumora 后端 Go 迁移 — 最终 Handoff（dev_go）

> 基准：`dev_go` @ `ddceaa9`（已推送 `origin/dev_go`，见 `git log dev_go` 本地验证）
> 范围：仅后端 `server/`（不含 `src/` 前端、`electron`、`capacitor`、`agent-fuse`、`public`）
> 约束：零 schema 变更；所有写操作使用工作目录绝对路径；真实 PG/Redis 测试通过才算完成
> 推导：本文件的“已完成/未实现”均由 `dev_go...main` 差异与工作区源码对比推导，非估算

## 1. 基准与分支

- `main`：`cumora baseline before Go migration`（规范作为 Go 迁移的权威比较基准）
- `dev_go`：当前工作分支（本次 handoff 落点 `ddceaa9`），含约 38,677 行新增（含约 11,439 行测试）
- 差异：`git diff --stat origin/main...dev_go` 显示约 200 文件变更；`server/` 本体在 `dev_go` 未被改动，新增能力落地在 `server-go/` 与 `poc/`

## 2. 迁移范围与零变更约束（对照 `docs/GO_MIGRATION.md`）

- 迁移对象：`server/`（约 65,952 行 TS 后端）
- Go 实现总量：约 21,898 行（含测试约 33,337 行）；对应覆盖率约 1:3（每 3 行 TS 约 1 行 Go + 额外测试与 CRDT/MCP 依赖）
- 零 schema 变更：`server-go/migrations/00001_schema.sql`（约 93KB）一次性迁移，仅读写 61 表，无 DDL 变更
- 外部约束：测试依赖真实 Postgres 与 Redis；`GOTOOLCHAIN=auto`；集成测试在 `poc-test-*` 命名空间并清理

## 3. 结论：还有什么没有实现

### 3.1 最大结论

`dev_go` 的 `server/` 与 `main` 分支的 `server/` 基本一致（文件数均为 179 个 TS），因此从分支差异来看，`server/` 侧尚未出现 `router.ts` 以外的业务重构式替换。Go 侧的实质增量在 `server-go/`（93 个非测试 Go 文件），覆盖了后端最核心的子集，但并非 1:1 行数对等的“完全实现”。

### 3.2 已完成（以 `dev_go...main` 证据为基准）

- **基础设施**：`server-go/migrations`、`server-go/internal/infra`（seen/hold/rate/claim）、`internal/presence`（Redis 化的在线/离线/打字状态）
- **文档协同**：`poc/` 阶段 PoC（`ygo` 顺序与持久化、`eino` 模型调用路径）、`internal/document` 房间/持久化与 `cmd/documents` 文档 WS
- **Runtime 最小闭环**：`internal/runtime` 的 JWT/inbox/runs/llm-calls/sse + `internal/agent` 核心契约（指纹、turn-status、triage、seen 边界）
- **业务域骨架**：`internal/api` 已具备 conversations/messages/reactions/participants/documents/boards/cards/calendar/polls/search/invitations/companies 等 REST 与 WS 骨架
- **运维骨架**：`internal/computer` 的 daemon/coordinator/orchestrator/registry（配对、心跳、wake/retry、调度面）与 `internal/workers` 的 rollup/sweep（`agent_runs`、`tier` 到期）

### 3.3 未完成或仍需收敛（详细清单）

> 按 `GO_MIGRATION.md` 的后端全量口径整理，均为 `server/src` 已有但 `server-go` 尚未等量实现的业务或流程。

#### A. `api/router.ts` 及其依赖（261KB，约 6,094 行）

- 覆盖描述：会话、消息与权限体系（direct/pin/mute/members/typing/read）、reactions、污染物处理、参与人/公司/项目、邀请与 tier、sub2api 配额
- Go 侧现状：`server-go/internal/api` 骨架约 10,566 行测试覆盖下的部分 parity（含约 3,079 行 boards 算子与 882 行 shipping 路由），但总规模仅为原 `api/router.ts` 单文件的约 1.7 倍，仍未达到原路由层 6K 行的多租户与配额逻辑的 1:1 覆盖

#### B. `agents/cli.ts`（272KB，约 6,007 行）与 `agents/computer/daemon.ts`（137KB，约 2,601 行）、`agents/computer/engine.ts`（78KB，约 1,534 行）

- 覆盖描述：`cumora` CLI 世界动作全集与 BYOA 行为（本地 claude/codex 会话、AdaptivePacer、并发信号量、本地 triage、引擎会话生命周期）
- Go 侧现状：
  - `internal/agent`（含 `cli.go` 约 6K 行等价、`cli_test.go` 约 9.6K 行）仅覆盖部分 CLI 路径
  - `internal/computer` 约 1,542 行（含 `engine.go` 约 342 行 + `codex_engine.go` 约 463 行 + `daemon.go` 约 344 行），与 `daemon.ts + engine.ts`（约 4,135 行）相比仍为局部实现
  - 原始 PoC 预期为“大件工作”（2-4 周到 1-2 月级别），当前仍需收尾

#### C. `agents/turn.ts`（166KB，约 3,516 行）与 Eino 集成

- 覆盖描述：多跳工具循环（200 次）、压缩 75%/95%、turn-status 协议、steering、busy 心跳、指纹幂等、图像剥离重试、每跳账本
- Go 侧现状：
  - `internal/agent/turn.go` 约 396 行 + `turnrunner.go` 约 268 行 + `einomodel.go` 约 102 行 + `turn_test.go`/`turnrunner_test.go`
  - 整体为 `turn.ts * 4K` 行的约 1/5，且 `server-go/go.mod` 尚未直接落地 `GO_MIGRATION.md` 预期的 `eino`/`eino-ext` 全量编排，仅保留模型调用骨架
  - 仍缺：多跳完整策略、上下文压缩、steer 中断与 per-hop 账本的完整等价

#### D. `agents/runtime/orchestrator.ts`（54KB，约 1,257 行）与 FS 契约

- 覆盖描述：`ensurePod(kubectl apply)`、FUSE 准入（0.90 拒绝）、PVC GC、已完成 Pod GC、集群压力监控
- Go 侧现状：`internal/computer/orchestrator.go` 约 438 行 + `coordinator.go` 约 343 行，未达到原 orchestrator 全量
- 追加缺口：`agents/runtime` 下 `fs-endpoints.ts`、`fs-namespace.ts`、`http-client.ts`、`client.ts` 约 19,694 行涉及的 FUSE/运行时 filesystem 契约仍未在 Go 侧重建

#### E. `ws.ts`（26KB，约 659 行）与 `documents/rooms.ts`（33KB，约 854 行）

- 覆盖描述：消息/typing/presence 扇出、Yjs 文档帧、WS 背压（2MiB 缓冲 / 8MiB 断开）、Redis 文档扇出与持久化
- Go 侧现状：`internal/api/ws.go` + `ws-doc`/`ws-presence` 测试、`internal/document/room.go` + `cmd/documents` WS，仍为阶段 3 的骨架 parity，未达到主 WS 与文档房间全量 parity

#### F. `shipping-maintenance.ts`、`email*.ts`、`admin.ts` 及后台 worker 全家桶

- 覆盖描述：`email.ts`（约 1,028 行，Resend 出站与 `transport_status` 状态机）、`admin.ts`（约 780 行）、`shipping-maintenance.ts`（release 与周回测维护）、15+ 个 `start*` 后台任务
- Go 侧现状：`internal/api/shipping.go`（约 882 行）、`internal/workers`（`rollup.go`/`sweep.go` 约 304 行）、`internal/api/emailpush.go` 等，已有 `sweep` 语义但未覆盖全部后台任务

#### G. 前端与多端壳（明确不在迁移范围，但需在 handoff 中明确记录）

- 包含 `src/`（约占全仓差异主要部分）、`electron`、`capacitor`、`agent-cli`、`agent-fuse`、`public` 等
- 结论：这些目标按 `GO_MIGRATION.md` 已声明为**不在迁移范围**，不应计入后端未完成，但必须在 handoff 明确声明以避免误判

## 4. 当前验证状态（按工作区证据）

- `server-go` 全量回归：`GOTOOLCHAIN=auto go test ./...` 覆盖 12 包；真实 PG 为 `192.168.10.241:5432`、真实 Redis 为 `192.168.10.241:6379`
- `GOTOOLCHAIN=auto go vet ./...`：在 `server-go/` 内通过
- 关键启动：`server-go/cmd/server/main.go`（约 4.3KB）已具备监听与工作树装配骨架
- PoC：`poc/internal/einopoc/eino_test.go`（5 项）与 `poc/internal/ygoroom/*`（12 项）验证 CRDT 与模型调用路径
- 迁移前提：`docs/GO_MIGRATION.md` 状态仍为“调研完成，待 PoC 验证”；本 handoff 的行为基线来自 `docs/GO_POC.md`

## 5. 剩余工作收敛建议（按 GO_MIGRATION §11/§12）

1. 优先收敛 `agents/computer/*` 与 `agents/cli.ts` → `internal/agent/computer + cli` 的 1:1 行数 parity，并为 6000 行 CLI 增加分批次集成测试
2. 补齐 `agents/turn.ts + turn-compaction/turn-stream` → `internal/agent/turnrunner` 的真实多跳与压缩语义
3. 补齐 `agents/runtime` 的 FS 契约与 `ws.ts/documents/rooms.ts` 的主 WS 深度 parity
4. 视目标验收标准补齐剩余 `start*` worker 与 `shipping/email/admin/oauth` 的生产化 parity，并为关键路径增加线上回归与切流演练

## 6. 生成信息

- 生成分支：`dev_go`
- 生成位置：`/home/cuczhangyi/workspace/go-cumora-dev_go/docs/GO_HANDOFF_FINAL.md`
- 生成时间：以 `git log dev_go -1` 为准（当前本地 handoff 落点 `ddceaa9`）
- 生成方式：本次 handoff 由当前工作区状态直接生成；未引入新的业务假设，也未修改 `GO_MIGRATION.md` / `GO_POC.md` 结论

## 7. 使用与历史

```bash
cd /home/cuczhangyi/workspace/go-cumora-dev_go/server-go
GOTOOLCHAIN=auto go test ./...
GOTOOLCHAIN=auto go vet ./...
```

- `docs/GO_HANDOFF.md`：阶段 3 中途快照
- `docs/GO_HANDOFF_FINAL.md`：本文件，最新的 dev_go 最终 handoff（本次按对比结果重建）
- `docs/GO_MIGRATION.md` / `docs/GO_POC.md`：迁移方案与 PoC 清单（权威依据）
