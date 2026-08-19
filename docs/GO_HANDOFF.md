# Cumora Go 迁移 — Handoff(交接文档)

> 生成:2026-08-19
> 分支:`dev_go`(worktree:`/home/cuczhangyi/workspace/go-cumora-dev_go`)
> 最新提交:`8983055 docs: record REST route-domain progress`(全部已推送 origin/dev_go,工作区干净)
> 对应计划:`docs/GO_MIGRATION.md`(§11 阶段 0-5)、`docs/GO_POC.md`(阶段 0 验收,已完成)

---

## 0. 环境与铁律(接手必读)

| 项 | 值 |
|---|---|
| PostgreSQL | `192.168.10.241:5432`,用户 `root`/`root`,库 `cumora_poc`(61 表,Go 侧**零 schema 变更**) |
| Redis | `192.168.10.241:6379`,密码 `redis6379` |
| Go 工具链 | 本地 go 1.25.0;所有命令前加 `GOTOOLCHAIN=auto`(goose/ygo 需 ≥1.25) |
| 工作目录 | 一切写操作用**绝对路径** `/home/cuczhangyi/workspace/go-cumora-dev_go/...`(write 工具相对路径会落到 main worktree,历史上多次踩坑) |
| 测试数据 | `poc-test-*` 命名空间,测试自清理;DSN URL 形状校验防误删 |
| 流程 | 每个可验证里程碑 → `git commit` + `git push`(dev_go → origin/dev_go) |

验证命令:
```bash
cd /home/cuczhangyi/workspace/go-cumora-dev_go/server-go
GOTOOLCHAIN=auto go test ./...        # 8 包全绿
GOTOOLCHAIN=auto go vet ./...         # 干净
```

---

## 1. 总体进度(对照 GO_MIGRATION.md §11)

| 阶段 | 状态 | 说明 |
|---|---|---|
| 0 PoC | ✅ 完成 | 轨道 A(ygo)12/12、轨道 B(eino agenticopenai.ResponsesModel)5/5;决策已记录 |
| 1 数据层+运行时骨架 | ✅ 完成 | goose 61 表/174 索引;Redis seen/hold/claim/rate;最小闭环;/runtime JWT+inbox/runs/llm-calls |
| 2 CLI+协调契约 | ✅ 完成 | reply 三闸门+monologue、scheduler、wake-retry、stall nudge、busy 心跳、worklog、polls、agenda;14 CLI 子命令;回合协议(指纹幂等/turn-status/完成验证/steering/turn runner) |
| 3 REST+WS+文档 | 🟡 核心完成 | 文档协同(ygo,双 tab 12/12)+ WS 帧协议/背压 + presence + REST 骨架+5 端点域已完成;**余:board 详情/卡片、calendar、poll、email、admin、shipping、upload、search、OAuth 路由 + 主 WS 消息扇出** |
| 4 BYOA daemon+workers+k8s | ⬜ 未开始 | daemon 状态机、15+ worker 统一、镜像/k8s |
| 5 切流 | ⬜ 未开始 | 影子流量 → 灰度 → 全量 |

验收标准对照(GO_MIGRATION.md §12):协议/契约类已具备 Go 侧证据;前端全功能可用、benchmarks 双跑、压测对比未做(依赖阶段 3 余项与阶段 5)。

---

## 2. 代码地图(server-go/,87 个 .go 文件;非测试 ~7.7K 行 + 测试 ~4.9K 行)

```
server-go/
├── migrations/00001_schema.sql     # 61 表 DDL(goose;从 migrate.ts 提取)
├── cmd/
│   ├── migrate/main.go             # goose 迁移入口
│   ├── schemacheck/main.go         # schema 与 Node 基线一致性检查
│   └── documents/{main.go,ws_test.go}  # ygo 文档协同 WS 服务(doc 帧协议+背压 2MB/8MB)
├── internal/
│   ├── agent/                      # 阶段 1+2 核心(45+ 测试)
│   │   ├── cli.go                  # CLI 骨架 + exit code(1=error/2=HELD)
│   │   ├── reply/三闸门            # seen 预检(①)+verbatim 预检(②)+事务内重检(③,仅 2 人 DM 豁免)
│   │   ├── scheduler.go            # CH_MESSAGE_NEW 订阅/claim 60s/预算 30min/低优先级 20min/fanOut 信号量
│   │   ├── wakretry.go             # 唤醒重试(60 次上限,指数退避)
│   │   ├── stallnudge.go agenda.go # 主动唤醒(claim+冷却+decline 封顶;卡片/日历到期)
│   │   ├── busy.go                 # busy 心跳 TTL 5s 续 2s(wake vs steer 分流)
│   │   ├── turn.go turnrunner.go turnstatus.go completionverify.go
│   │   │                           # 回合:hop≤200、指纹幂等、语义完成验证、steering
│   │   ├── kanban.go card.go calendar.go doc.go poll.go pollwake.go
│   │   │                           # 世界动作:看板/卡片/日历/文档/投票(+投票唤醒)
│   │   ├── email.go                # email reply 提升(write-first outbound)
│   │   ├── glance.go inbox.go memory.go status.go skills.go claim.go worklog.go privatechat.go
│   │   └── fingerprint.go steer.go
│   ├── api/                        # 阶段 3 REST(8 测试)
│   │   ├── auth.go                 # sha256-b64url 会话解析(过期/闲置/封禁)+ 租户门 + 角色门
│   │   ├── server.go               # mux + withAuth + {error} 形状
│   │   ├── conversations.go        # GET 侧栏列表(预览/未读/静音/成员作用域)
│   │   ├── messages.go             # GET 历史(before= 游标/limit 钳制 1-500/升序/poll 汇总/email 载荷)
│   │   │                           # + POST 发送(原子 sequence→CH_MESSAGE_NEW;见 server.go)
│   │   ├── participants.go         # GET 名册(busy lease 清扫 15s/email 安全解析/agent 地址计算)
│   │   ├── documents.go            # GET/POST 文档(title 兜底/会话钉租户校验)
│   │   └── boards.go               # GET/POST 看板(Todo/Doing/Done 种子列/CH_BOARDS 事件)
│   ├── document/                   # ygo 房间(追加日志/快照/越序整合/60s grace)
│   ├── presence/                   # 多端合并(0→1 avail/1→0 resting)+ 启动降级
│   ├── runtime/                    # /runtime JWT、inbox(probe 不推进)、runs、llm-calls
│   ├── infra/redis.go              # seen/hold/claim/rate 封装(Lua 单调 seen、GET+DEL hold)
│   └── workers/rollup.go           # llm_calls rollup 小时桶(advisory-lock 选主)
└── poc/                            # 阶段 0 双轨 PoC(ygo-server/eino/前端测试页/fixtures)
```

测试面:agent 45+、api 8、document 4、presence 2、runtime 3、workers 2、infra 4、cmd/documents(WS)若干 — 全部真实 PG/Redis 集成。

---

## 3. 已确立的关键决策

1. **Yjs 引擎**:Deln0r/ygo v1.16.0(PoC 12/12;V1/V2 字节线兼容,poc 双 tab 真实 yjs 客户端验证收敛/重连/回放)。
2. **LLM 路径**:eino-ext `agenticopenai.ResponsesModel`(v0.2.2;PoC 5/5,wire 形状与 Node 一致)。
3. **邮件 mock**:RESEND_API_KEY 未设 → 'sent'(Resend mock 语义保留)。
4. **测试残留**:rollup 全表扫描,断言按公司作用域化(跨 run 残留从 3 bucket 变 12 的教训)。
5. **GoFrame 未用**:实际用 net/http mux + pgx 直连 —— 迁移语义优先,框架层保持最小。

---

## 4. 阶段 3 余项清单(下一步从这里继续)

REST 路由域(参照 `server/src/api/router.ts` 6094 行,逐域对齐):
- [x] board 详情(GET /boards/:id 列+卡片+评论数;mentions jsonb→[] 强制)
- [x] 卡片创建(POST /boards/:id/cards;parseMentionTargets 边界规则逐字对齐;位置 MAX+1000)
- [x] 卡片变更+评论(PATCH/DELETE、评论 GET/POST/DELETE author 门、card.moved vs card.updated)
- [x] calendar(GET/POST 列表创建 + GET/DELETE 单个;隐私可见性子句;recurrence/reminder 校验)
- [x] reactions(POST /messages/:id/reactions toggle;membership 门+BumpClimate+CH_REACTIONS)
- [x] 会话创建(POST /conversations;成员校验/caller 自动加入/counters 种子)
- [x] topic(POST /conversations/:id/topic;member-only+CH_CONVO_UPDATED)
- [x] 已读(POST /conversations/:id/read;membership 门+UPS last_read_at)
- [x] 会话辅助:title/direct/pin/mute/members/leave/typing(全 member 门 + conversation/member 校验)
- [x] search(四桶:participants/rooms/groups/messages;LIKE 转义+JWT 作用域)
- [x] uploads(本地 25MB + MIME 禁 html + nosniff/attachment + capabilities;R2 预留)
- [x] auth 扩展:me/preferences(logged-in)、logout(幂等)、auth/me、ws-ticket(60s 一次性)
- [x] admin(me/settings/users/stats;withAuth+requireAdmin 门)
- [x] calendar PATCH / run-now / dispatches(隐私门 + 校验 + 调度原子去重)
- [ ] shipping(shipping-router.ts 880 行:feature/status/risk/verification/friction/regression 生命周期)
- [ ] OAuth/invitations/tier/health/og + email(除 reply 外的 send/thread/inbound) + push(除 register/unregister 外的 APNs/FCM 投递)
- [ ] 主 WS 消息扇出(ws.ts 659 行:消息/typing/presence(avail/resting) 扇出、Yjs 文档帧合并、WS 背压 2MB/8MB)
- [ ] BYOA daemon(daemon.ts 2.6K 行)与 orchestrator 迁移

阶段 4:BYOA daemon(daemon.ts 137KB 状态机:防抖 2.5s/信号量 6·8/spawn≥500ms+AdaptivePacer/429 冷却 60s)、engine 适配(claude stream-json/codex JSON-RPC)、orchestrator(kubectl/FUSE 准入)、15+ worker 统一、镜像/k8s 清单。
阶段 5:影子流量 → 灰度 → 全量;`server/src/__integration__/` 20+ 集成测试迁 Go(`test/` 包,`INTEGRATION_DATABASE_URL` 门控)。

> 注意:router.ts 中 boards 相关路由搜索可能因格式差异 grep 不到,直接按行号区间读文件(如 sed -n '4961,5150p')。

---

## 5. 已知坑(历史教训)

- **write 工具相对路径** → 落到 main worktree;必须绝对路径。
- **users 表列名**:Node 侧 `display_name`(无 `name` 列)——GET /me 首版就错在这。
- **/me 无租户门**(设计如此):wrong-tenant 断言要用消息端点,不能用 /me。
- **REST 错误形状**:`{error: "..."}`(前端 api/client.ts 依赖);membership 拒绝一律 404 不透明。
- **seedRestFixture**(server_test.go):users/companies/company_members/sessions/participants/conversations/counters 一体的夹具;conversation 需要 conversation_counters 行,消息发送才有 sequence。
- **heredoc 写 Go 文件**:含 `EOF` 字样时 bash here-doc 会截断 → 用 write 工具。
- **GOTOOLCHAIN=auto** 必加;本地 go 1.25.0,goose v3.27.3 要求 ≥1.25.7 会自动下载。

---

## 6. 验证证据快照(2026-08-19)

```
$ GOTOOLCHAIN=auto go test ./...
ok  internal/... {agent, api, document, infra, presence, runtime, workers, cmd/documents}
$ GOTOOLCHAIN=auto go vet ./...   # 无输出 = 干净
$ git status                       # 干净;dev_go 与 origin/dev_go 同步(8983055)
```

阶段 0 PoC:poc/run-integration.mjs 12/12(双 tab 收敛/离线重连/awareness/持久化回放)+ eino_test 5/5。
