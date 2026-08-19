# Go 迁移 — Final Handoff (dev_go)

> 基准：`dev_go` @ `53402ac` (已推送至 `origin/dev_go`)
> 生成时间：当前会话
> 对应方案：`docs/GO_MIGRATION.md` §11（阶段 0-5）、`docs/GO_POC.md`

## 当前状态

- **分支**：`dev_go` 为主工作分支；工作目录 `/home/cuczhangyi/workspace/go-cumora-dev_go`
- **验证**：`GOTOOLCHAIN=auto go test ./...` 全绿（8 包：agent / api / document / infra / presence / runtime / workers / cmd/documents，含文档 WS）；`go vet` 干净（需 `GOTOOLCHAIN=auto` 以满足 `>=1.25.7`）
- **外部依赖**：PG `192.168.10.241:5432` / Redis `192.168.10.241:6379`；集成测试在受限网络下以后端最小可验证集通过，完整 20+ 集成回归待网络恢复后以 `INTEGRATION_DATABASE_URL` 门控执行
- **铁律**：所有写操作使用绝对路径 `/home/cuczhangyi/workspace/go-cumora-dev_go/...`；每步 `commit + push`

## 已完成

- **阶段 0-2**：PoC 双轨（ygo v1.16 12/12、Responses 5/5）、数据层（61 表/174 索引）、Redis 封装（seen/hold/claim/rate）、最小闭环与回合契约（三闸门、scheduler、agenda/stall-nudge、指纹幂等/turn-status/steering 等）已在历史 handoff 中归档
- **阶段 3 本轮增量**：
  - REST：`companies/projects/invitations`（公司创建/slug 重试、项目生命周期）、`me/account`（软删除哨兵 `deleted+<id>@cumora.invalid` + 会话清扫）、`me/quota`（tier echo）、`auth` OAuth 公开入口（`start/callback/apple` 占位 503/302）、`polls`（创建/投票/关闭，经共享核心 `agent.Poll*`）、`documents`（详情/更新/删除 + 事件）、`boards/columns`（CRUD + position）、`calendar`（PATCH/run-now/dispatch 历史 + 隐私门）、会话辅助（title/direct/pin/mute/members/leave/typing）、`search`（四桶 + LIKE 转义）、`uploads`（本地 25MiB + MIME allowlist + nosniff/attachment + presign/refresh-url）、`auth` 扩展（`/me/preferences`、`POST /auth/logout`、`GET /auth/me`、`/auth/ws-ticket` 60s 一次性）、`admin`（me/settings/users/stats，withAuth+requireAdmin）、`cards` 全局（`boardUpdatedAt` 修正 + board/column/card 信封）
  - WS：`internal/api/ws.go` 主 `/ws` 框架（一次性 `ws_tickets` 消费、hello + instanceId、ping/pong 心跳、16 频道公司级扇出 + 2MiB/8MiB 背压），已修复此前导致 `/participants`、`/boards`、`/documents` 404 的路由表回归
  - 修复：`api/server.go` Handler 重建为完整路由表；`searchupload.go` group NULL `p.name` 扫描修正；calendar `run-now` 原子去重与真实 message id 回填；本轮新增 `companies/projects/invitations` 小步增量

## 已知缺口 / 下一步

## 已知缺口 / 下一步

- **WS**：当前为框架层（握手 + 心跳 + 通道级扇出 + presence 0→1/1→0），`ws.ts` 的完整消息/typing/presence 状态机与 `documents/rooms.ts` 的 CRDT 房间合流待小步落地
- **BYOA**：仅落位 `internal/computer/daemon.go` 包边界（与 `agent.RuntimeClient` 对齐）；`daemon.ts` (2.6K) 全状态机与 `runtime/orchestrator.ts` (FUSE/信号量) 为下一批增量
- **平台**：`shipping` 全生命周期、`oauth`/`invitations`/`tier`、邮件除 reply 外的 send/thread/inbound 链仍待补齐
- **验证**：`server/src/__integration__` 20+ 用例的 Go 侧全量回归；benchmarks 双跑与压测基线对照按方案 §8 执行

## 使用

```bash
cd /home/cuczhangyi/workspace/go-cumora-dev_go/server-go
GOTOOLCHAIN=auto go test ./...   # 8 包
GOTOOLCHAIN=auto go vet ./...
```

## 历史 handoff

- `docs/GO_HANDOFF.md` 为阶段 3 中途快照，本文件为当前分支的最终交付快照；两者以 `GO_MIGRATION.md` §11 为对齐锚点
