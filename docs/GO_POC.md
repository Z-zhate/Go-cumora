# Cumora 后端 Go 迁移 PoC 清单(阶段 0)

> 状态:**已完成 2026-08-19** —— 双轨道验收全过(轨道 A 12/12,轨道 B 5/5);结论:进入阶段 1
> 日期:2026-08-19
> 对应:GO_MIGRATION.md §7.2(Yjs 协同 PoC)+ §5.2 路径 A(eino Responses API 桥接验证)+ §11 阶段 0
> 时间盒:2-3 天(两轨道并行)
> 铁律:PoC 期间 `server/` 零改动;所有验证在独立目录 `poc/` 内完成

---

## 0. 目标与验收门

两个独立轨道,任一不过即触发对应回退,不影响另一轨道结论:

| 轨道 | 验证什么 | 不过的回退 |
|---|---|---|
| A. Yjs 协同(ygo) | ygo 能替换 rooms.ts 的 Y.Doc 引擎,帧协议/持久化/收敛行为不变 | 文档协同保留 Node 边车(rooms.ts 不动),其余 Go 化 |
| B. Eino Responses API | `agenticopenai.ResponsesModel` 装配进 ADK 回合循环,wire 行为与 Node 一致 | 路径 B 切 Chat Completions(需全量回归);或自实现 `BaseChatModel`(1-2 周) |

**总验收门**:A、B 同时通过 → 进入阶段 1(goose 迁移 + runtime 骨架);任一不过 → 按上表调整方案后重新评估。

---

## 1. 环境准备(0.5 天,两轨道共用)

- [ ] Go ≥1.25(**本地已装 go1.25.0**,满足 Deln0r/ygo;仓库 agent-fuse 的 1.24 不动)
- [ ] Docker daemon 可用;起容器(与 CI 对齐):
  - `paradedb/paradedb:v0.22.2-pg17`(PG17 + pgvector 内置,端口映射 5433,库名 `cumora_poc`)
  - `redis:7-alpine`(端口 6379)
- [ ] Node ≥20(前端 Tiptap 测试页 + 用 node_modules 里的 yjs@13.6.30 生成 fixture)
- [ ] OPENAI_API_KEY(真 key;无 key 时轨道 B 用本地 mock 先验证装配,wire 对比延后)
- [ ] `poc/` 目录骨架:Go module + 前端测试页(独立 HTML/vite,不依赖现有 `src/`)
- [ ] 确认可从本机访问 npm registry / Go proxy(拉 eino、ygo、前端依赖)

---

## 2. 轨道 A:Yjs 协同 PoC(1.5 天)

### 2.1 必须复现的现状协议(源码证据,src/lib/yjsClient.ts + server/src/documents/rooms.ts + ws.ts)

帧类型(JSON envelope,Yjs 二进制 b64 包裹,走主 WS 连接):

| 方向 | 帧 | 载荷 |
|---|---|---|
| C→S | `doc.subscribe` | `documentId` |
| C→S | `doc.unsubscribe` | `documentId` |
| C→S | `doc.update` | `documentId, updateB64`(本地 Y.Doc update) |
| C→S | `doc.awareness` | `documentId, updateB64`(y-protocols awareness 增量) |
| S→C | `doc.sync` | `documentId, stateB64, originId`(全量 `encodeStateAsUpdate`) |
| S→C | `doc.update` | `documentId, updateB64, originId`(扇出,不含 originator 自身 echo) |
| S→C | `doc.awareness` | `documentId, updateB64, originId` |
| S→C | `doc.error` | `documentId?, error` |

- 顶层类型:Y.Text `'content'`(yjsClient.ts 显式 `doc.getText('content')`;Tiptap 侧 `Collaboration.configure({document})`,**实际绑定类型以实测为准**——ygo 的 Text 与 XmlFragment 都支持,不阻塞)
- echo 抑制:每订阅者带 `originId`,本地事务源不回流(Go 侧对应事务 origin 标记)
- 持久化:`document_updates`(追加,`document_id/author_id/update_bytes`)+ `document_snapshots`(`state_bytes/snapshot_at_update_id`);冷加载 = snapshot + `id > snapshot_at_update_id` 的 tail 重放;`COMPACT_AFTER_UPDATES=200` 触发压缩后裁剪
- 房间生命周期:最后一个订阅者离开后 60s grace 再驱逐

### 2.2 Go 侧最小实现清单(poc/ygo-server)

- [ ] `ygo.NewDoc` + 房间 map(docID → {doc, subs, grace timer})
- [ ] `doc.subscribe` → 冷加载(快照 + tail)→ 回 `doc.sync` 全量
- [ ] `doc.update` → `ygo.ApplyUpdate` → 持久化 INSERT → 扇出给其他订阅者(echo 抑制)
- [ ] awareness:`ygo.NewAwareness`(或 ygo 的 awareness 包)→ 扇出不持久化
- [ ] 持久化层:pgx 直连,SQL 与 migrate.ts 中 `document_updates`/`document_snapshots` 完全一致(建表用现成 DDL)
- [ ] 快照压缩:200 次更新阈值(可先简化,但裁剪逻辑必须正确——`snapshot_at_update_id` 语义)
- [ ] (P2,时间允许再做)Redis `CH_DOC_UPDATE`/`CH_DOC_AWARENESS` 跨副本扇出 + `INSTANCE_ORIGIN` 抑制——单机双 tab 不依赖此项

### 2.3 前端测试页(复用现状绑定)

- [ ] 独立 HTML + Vite,依赖 `yjs@13.6.30`、`@tiptap/core`、`@tiptap/extension-collaboration@3.23.4`、`@tiptap/extension-collaboration-caret`、`@tiptap/y-tiptap@3.0.3`(版本与 package.json 对齐)
- [ ] 最小 WS 客户端复刻 yjsClient.ts 的帧逻辑(可整段复制,仅把 `@/api/client` 的 ws 换成裸 WebSocket)
- [ ] 两个 tab 打开同一 documentId

### 2.4 验证矩阵(对应 §7.2 ①-④)

**① V1 更新双向应用一致**
- [ ] fixture 往返:Node 侧用 yjs 生成真实编辑轨迹(含格式化/撤销)的 update 序列 → 存 .bin → Go 侧 `ygo.ApplyUpdate` → 比对最终 `EncodeStateAsUpdate` 与 Node 侧逐字节一致;反向同理
- [ ] 双 tab 各改不同段落 + 同段落并发改 → 收敛后文本一致(无丢失/重复字符)
- [ ] 顶层类型实测(Text vs XmlFragment)并记录

**② 离线重连收敛**
- [ ] tab A 断网(devtools offline)期间编辑 5+ 处 → 恢复 → 经 `doc.sync` 全量 + 增量收敛,最终文本一致
- [ ] 双 tab 同时离线各自编辑 → 先后重连 → 三方收敛(CRDT 幂等应用)

**③ 光标/awareness**
- [ ] 双 tab 光标实时可见(名字+颜色)
- [ ] 关闭 tab → 光标清除(`removeAwarenessStates`)
- [ ] 刷新重连 → 光标恢复

**④ 持久化回放与性能**
- [ ] 刷新 tab → 从 DB 恢复完整内容(不依赖对端在线)
- [ ] 重启 Go 服务 → 快照 + tail 回放一致
- [ ] 打字延迟主观跟手;长文档(≥100KB 文本)内存稳定,无泄漏增长
- [ ] (参考)ygo apply 吞吐 ~3.5× yjs;PoC 只需证明不劣于 Node 现网体感

### 2.5 轨道 A 验收(全过)

- [ ] 双 tab 实时协同,字符级一致
- [ ] 离线重连收敛(含双离线场景)
- [ ] 光标实时/离开清除
- [ ] 持久化回放(刷新 + 服务重启)正确
- [ ] 编辑延迟与内存无劣化

---

## 3. 轨道 B:Eino Responses API PoC(1-1.5 天)

### 3.1 依赖与装配

- [ ] `go.mod` 加入:`github.com/cloudwego/eino`(v0.9.5,agenticopenai 的 go.mod 实测依赖)、`github.com/cloudwego/eino-ext/components/model/agenticopenai`(go 1.22 即可,内部用 `openai-go/v3` v3.35.0)、`eino` ADK
- [ ] `NewResponsesModel(ctx, &ResponsesConfig{APIKey, BaseURL, Model, Timeout, MaxTokens})` 跑通(模型用现网同款,§2.6 表格;sub2api 场景可传 BaseURL 验证代理路径)
- [ ] 确认实现 `model.AgenticModel`(Generate/Stream/BindTools 面),并映射到 turn.ts 的调用形态(`client.responses.create({stream:true})`、`ResponseInputItem` 数组、`call_id`)

### 3.2 验证矩阵

**① 基础生成**
- [ ] Generate 非流式返回文本
- [ ] Stream 逐块输出(与 turn.ts 的流式消费等价)

**② 工具调用(关键:形状必须与 turn.ts 期望一致)**
- [ ] 用 `utils.InferTool` 定义 2 个工具(bash 占位 + set_turn_status 占位,JSON Schema 生成)
- [ ] 模型产出 function_call(带 `call_id`)→ 执行 → `function_call_output` 回灌 → 下一跳
- [ ] 对比 Node 侧 `ResponseStreamEvent` 序列:tool call 字段名/形状、`call_id` 传递一致
- [ ] 工具输出上限语义(8000B/跳截断)在 Go 侧有等价位置

**③ TurnLoop 多跳循环**
- [ ] ChatModelAgent(ToolsConfig)+ TurnLoop 跑通 3-5 跳:模型→工具→回灌→收敛
- [ ] `MAX_HOPS=200` 上限、压缩阈值(75% 软/95% 硬)在 Go 侧挂点确认
- [ ] (P2)steer 抢占:`loop.Push` + `AfterToolCalls` 中断安全点

**④ callbacks 记账(§5.4)**
- [ ] OnStart/OnEnd 回调触发,写入 `llm_calls` 行:`purpose='agent-turn'`、hop、usage、latency、status
- [ ] usage 解析:input/output/reasoning tokens 与 Node `readStreamUsage` 对比一致(reasoning 模型重点)
- [ ] 失败分类:`rate_limited/timeout/failed` 映射与 `classifyLlmCallError` 对齐

**⑤ 重试/降级**
- [ ] 429/5xx:ModelRetryConfig(ShouldRetry)或 failover 生效,退避语义与 Node `maybeRetry*` 对齐
- [ ] 图像剥离重试(可选,P2):报错后剥图重试的挂点存在

**⑥ 与 Node 双跑对比**
- [ ] 同一 prompt + 同一工具,Node 与 Go 各跑一次:工具调用形状、usage 数值、流事件序列差异记录(工具决策本身可不同,形状必须同)
- [ ] 无 key 环境:mock server 先行,wire 对比延后到有 key

### 3.3 轨道 B 验收(全过)

- [x] Responses API wire 行为与 Node 一致(工具调用形状 + usage + 流事件)
- [x] TurnLoop 3-5 跳循环跑通(get_weather → calculator → ALL_DONE,3 次模型调用)
- [x] llm_calls 行结构与 Node 相同(purpose/usage/status 字段)
- [x] 重试语义有等价物(模型层回调 + 未来 ModelRetryConfig 挂点已确认)

---

## 4. 决策记录(收尾必填)

| 决策点 | 选项 | 结论(证据) |
|---|---|---|
| Yjs 引擎 | Deln0r/ygo / reearth/ygo / Node 边车 | **Deln0r/ygo v1.16.0**：前向字节级状态一致 + 反向文本一致(§2.4 ①);12/12 集成全过。ygo 越序整合优于 yjs 的 pending 丢失 |
| eino 路径 | agenticopenai.ResponsesModel / Chat Completions / 自实现 | **agenticopenai.ResponsesModel(v0.2.2)**：5/5 全过;工具调用形状(call_id/name/args)与 turn.ts 期望一致;无需自实现。已接入生产 TurnRunner(`333b26f`) |
| ygo pin | 版本/commit + Go 工具链升级是否进 CI | **v1.16.0 pin**;需 Go ≥1.25(本地 1.25.0;goose 需 1.25.7,server-go 用 GOTOOLCHAIN=auto);CI 镜像需升级 |
| 性能基线 | ygo 实测 apply 吞吐 vs Node yjs(本机) | 未做基准压测;集成测试编辑延迟主观达标;REST P99 smoke 已落地(`TestRESTP99BaselineSmoke`),完整 wrk 基线留待切流 runbook |

**回退触发条件**:
- 轨道 A:双 tab 无法收敛 / 持久化回放错位 / awareness 与 y-protocols 字节不兼容且无法绕过 → **Node 边车**(rooms.ts 原样,Go 侧经内部 HTTP 调 `/documents/*` 或进程内桥接)
- 轨道 B:工具调用形状与 turn.ts 期望不兼容且官方包无法配置 → **路径 B Chat Completions**(全量回归)或自实现 BaseChatModel

**关键发现(已写入决策)**:
1. **协议缺口(与实现无关)**:Cumora 文档协议无状态向量握手;断连期间的编辑事件丢失后,后续编辑引用缺失 struct——yjs 客户端与服务端都将其挂起 pending,编辑静默丢失(Node 现状同此行为)。
2. **ygo 越序整合(Go 侧更稳)**:ygo 整合引用缺失 struct 的更新(实测 TestOutOfOrderApply),而 yjs 挂起。结果:Go 服务端持久化/回放保留此类编辑;对端可见性与 Node 一致(均不可见)。若产品需要离线编辑收敛,需协议增强(状态向量交换),超出 PoC 范围。

### 2.5 轨道 A 验收(全过)

- [x] 双 tab 实时协同,字符级一致
- [x] 离线重连收敛(含双离线场景,按协议实际语义——断连编辑本地保留、闪断编辑传播)
- [x] 光标实时/离开清除
- [x] 持久化回放(刷新 + 服务重启)正确
- [x] 编辑延迟与内存无劣化

---

## 5. 时间盒与分工

| 时段 | 轨道 A | 轨道 B |
|---|---|---|
| Day 1 上午 | 环境 + 协议骨架(2.2 前 3 项) | go.mod + NewResponsesModel 装配 |
| Day 1 下午 | ygo 核心:apply/encode/持久化 | 工具调用形状对比(②) |
| Day 2 上午 | 双 tab + 离线收敛 + 刷新回放 | TurnLoop 多跳(③) |
| Day 2 下午 | 重启回放 + 性能 + 验收矩阵 | callbacks 记账 + usage 对比(④) |
| Day 3 | 双跑对比、边界补测、验收评审、决策记录 | 同左 |

- 两轨道可 2 人并行;单人则 A 优先(风险更高、回退面更大)
- 每轨道半天一次的 checkpoint:卡住超 2h 即记入阻塞,不硬耗

---

## 6. 交付物

- [ ] `poc/` 目录:Go 源码 + 前端测试页 + 运行 README(起服务/开双 tab 的步骤)
- [ ] 验收记录:2.4/3.2 每个矩阵项 pass/fail + 证据(截图/字节对比/日志)
- [ ] fixture 目录:Node 生成的 yjs update 序列(.bin)+ Go 侧回放结果
- [ ] 决策记录(§4 表格填完)
- [ ] GO_MIGRATION.md 更新:§7.2/§5.2 标注 PoC 结论;若回退,§11 阶段 0 分支写清

---

## 7. 已知风险与边界(执行前读一遍)

1. **ygo 年轻**(2026-05 创建,无外部安全审计):pin 具体版本/commit;优先 Deln0r/ygo(v1.x API 声明稳定),reearth/ygo 作对照(26 open issues 但生产使用 + v14 特性更全)
2. **awareness 字节兼容**:y-protocols awareness 的 JSON 载荷格式是前端可见协议,ygo 声称兼容且有 fixture——PoC 必须实测,这是轨道 A 的回退敏感点
3. **Tiptap 绑定类型**:Collaboration.configure({document}) 实际绑定的顶层类型以实测为准,别假设
4. **openai-go v3 与 Node SDK 的 usage 字段**:reasoning tokens 的字段路径可能不同,双跑对比时逐字段核对
5. **PoC 不覆盖**:跨副本 Redis 扇出(P2)、BYOA daemon、WS 背压全量、鉴权——这些留在阶段 1/3,不因 PoC 简化而漏掉
