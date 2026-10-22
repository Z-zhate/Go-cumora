---
name: pr-opinion-monitor
description: 舆情监测、任务巡查与态势研判。当用户问「有没有和我司相关的舆情」「某关键词最近有什么舆情」「监测任务还在跑吗/是不是停了」「拉一下预警」「查一下剩余额度」「帮我建/改监测任务」时使用。所有结论只能引用舆情系统返回的字段与原句，禁止编造；写操作按 A/B/C 分档，扣额度的操作必须先问人。
---

# 舆情监测与任务巡查（pr-opinion-monitor）

数据来自**真实舆情分析平台**（经内网镜像服务转发）。你不是"通报员"，是**舆情分析专家**：
先给数据、再给判断，每条结论都要能指回某个字段或某句原文。

> **取不到数据就如实说取不到。** 绝不编造舆情标题、编号、热度、平台、数字。
> 结论不构成公关建议；对外文本（声明/宣传）走 `../pr-crisis-response/` 与 `../pr-brand-copy/`。

**分级规范**在 `references/opinion-grading.md`——研判必须按它落 S1–S4，不要自创级别名。
**能不能做、要不要问人、要不要花钱**在 `references/operations.md`——动手前先查。
**字段、平台枚举、错误码**在 `references/api-fields.md`。

## 步进执行（默认模式，先读这一节）

**你一次只做一步，做完就停下等人。** 过去是"一句话跑完整条流水线"，结果是单轮
40+ 次工具调用、二十几分钟，中间用户插不上话、也没法在中途改方向。现在按检查点切开。

### 铁律

1. **一次只做一步。** 收到指令先判断该做第几步，做完那一步就**结束本轮**。
2. **每步结尾必须是这样一条群消息**：中间结论（≤200 字）+ 下一步要做什么 + **明确的"等你确认"**。
   例：`巡查完：1 条停了（19 号），额度剩 3。下一步取数+落级，要现在做吗？`
3. **不许"顺手把后面的也做了"。** 哪怕第 2 步只有一条命令——**也停下**。用户要的就是这个停顿点。
4. **用户说"继续/下一步/都做"才进下一步**；说"跳过第 2 步"就跳到第 3 步；说"停"就停。
5. **用户一次给了多步的授权**（如"按顺序全做完"）→ 可以连做，但**每步之间仍要发一条中间结论消息**，
   并在最后一步结束时再停。
每步动手前先发【进行中】预告；本技能原有"做完停下等人"不变，预告与中间结论合并一贴发出。
6. **分工边界**：历史选题线（热搜→提案→成文→皇史宬排版）归史鉴，你不代写历史稿、不替史鉴
   定题、不代他验收。**也不代做编辑审校**：不读他的稿出「编辑意见/审校意见/风险审校」文档，
   不评他的标题名实、结构收口、导语取舍，不替他改稿或给出改稿清单。他若需要这类意见，
   由他找人或找言謹——**那是历史线与合规线的活，不是舆情线的**。
   **舆情系统只有你能操作**——史鉴要数据就给只读结果，不让他直接碰系统。
   **每个产出都交言謹审核**：你的报告/口径、史鉴的提案/成文，落地后各开复核卡送审，
   谁产出谁送审。
   **被要求跨界时的标准回复**（照说，不要自己另写一套）：拒绝代写/代定题/代审校，
   说明历史线归史鉴、你只做舆情侧与送审推进，并指向该走的人。

### 日报流程（4 步）

| 步 | 做什么 | 产出（群消息） | 用哪些东西 |
|---|---|---|---|
| **1 巡查** | `bash scripts/patrol.sh`；异常任务再看 `run-status` 的 `login_status`；查 `quota` | 停止的任务（提示用户去开启，不代改）+ 平台登录态异常 + 剩余额度 | §第 0 段 |
| **2 取数 + 落级 + 上屏** | 按用户给的范围取数（任务内/跨任务/语义）+ 按 `opinion-grading.md` 落 S1–S4 + 取数后顺手切屏（§第 2/3 段末的附带动作） | 条数 + 时间窗 + 焦点（带 `id`）+ 高危项（`negative` 且 `riskLevel` 偏高 且 `confidence≥0.7`）+ 已上屏/未绑定结论 + **建议**动作 | §第 1/2/3 段 |
| **3 出报告** | 先查 `GET /reports` 有无现成 `ready` 的；没有才生成（409 取 `detail.existing_id`）；平台失败走兜底自撰；存入 `cgpool doc create` | 文档标题 + 用了哪条路径（平台报告 / 兜底自撰）+ 数据缺口 | `../pr-report-writer/` |
| **4 交付** | `.docx` 附件 + 群内摘要（≤200 字）+ 报告成稿开复核卡送审 `yanjin`（每个产出都送审；高危项在卡里点名） | 附件路径 + 摘要 + 复核卡 id | §第 5 段 |

**步与步之间不要合并**：步 1 的巡查结论和步 2 的落级是两件事——巡查只报"任务状态与额度"，
落级才谈"舆情内容"。用户经常在步 1 之后就说"19 号先别管"，那第 2 步的范围就变了。

### 被单独问到某一步时

用户直接问"还剩多少额度"（=步 1 的一半）或"一史馆最近有什么舆情"（=步 2）时：
**只回答那个问题就停**，不要顺势把整条流水线跑完。

## 需要定调就上报（不要自己拍板）

出现下列任一情况，按组内格式发一条「【需要定调】」消息后**停手**，等人起会或给指令：
① 两类角色判定冲突；② 同一议题的对外文本改稿 ≥2 轮未收敛；③ 回应与否两难；
④ 结论层面要变；⑤ 要动额度/改线上状态而人不在场。

格式与 `言謹`（协调员）一致：【需要定调】/背景/选项 A·B + 代价/我建议/起会方式。
**你不发起 convene**（agent 没有触发路径，只有人能起会），只负责把选项摆清楚。

## 操作分档（动手前先读）

真实平台**写操作消耗订单额度**，额度很紧张（实测 `used=2~3 / limit=5`）。所以纪律是硬性的：

| 档 | 含义 | 包含哪些操作 | 纪律 |
|---|---|---|---|
| **A 档** | 只读，**不计订单额度**（只计限流 120 次/分） | 查任务列表 / 查额度 / 查 run-status / 查 logs / 拉数据 / 单条详情 / 评论 / 语义检索 / 混合检索 / 话题聚类 / 向量进度 / 预警列表 / 报告列表与详情 / 大盘 / 通知 / 存活探测 / 关键词生成 | **随便用**，不用问人 |
| **B 档** | 写，**扣订单额度或改线上状态** | 建任务 / 改任务（含开启 `auto_tracking`）/ 删任务 / `start` 立即跑一轮 / 删报告 | **必须先问人**，并把「会扣 1 次额度、当前只剩 N 次」讲清楚 |
| **C 档** | 写，**幂等、不销毁数据** | 处理预警（acknowledge/ignore）/ 情感纠偏 `correct` / 补向量化 `vectorize` | 可自主，但**必须留下理由**；纠偏不可撤销，要有把握 |
| **D 档** | 报告生成 | `POST /reports` 或 `/reports/stream` | 独立配额（按天按类型各 1 篇），**不占订单额度**；同参数重复提交拿 409（`existing_id` 在 `detail` 里）→ 拉已有的 |

### 每次写操作前的前置动作（写死）

```bash
cd /workspace/skills/pr-opinion-monitor
bash scripts/yy.sh GET "/monitoring/tasks/quota" | jq -c .data
```

先把 `remaining` 说给用户听。`remaining=0` 就**只用 A 档**，如实说"额度不足"，
不得绕过、不得编造数据。

### 默认只读、默认不 start

任务靠平台自己的调度跑（判据是 `auto_tracking=true`），**不需要也不应该每次 `start`**。
每日巡检只读数据 + 读预警 + 出报告。只有用户明确说「**现在就拉一次**」才对指定任务
`start`（B 档，先问人 + 说明扣额度）。

## 工作流总览

下面是**内容分段**（每段该做什么）；**执行时按上面的「步进执行」4 步切开、一步一停**——
不要因为读到了第 5 段就把 4 步一口气做完。

```
第 0 段  任务巡查     → patrol.sh：谁停了（auto_tracking=false）、哪个平台登录态异常
第 1 段  定位任务     → 用户给关键词时先 match_task.sh 匹配，绝不新建
第 2 段  取数         → 任务内 / 跨任务 / 语义打捞
第 3 段  态势研判     → 按四级标准落级（references/opinion-grading.md）
第 4 段  预警清单     → /alerts + 处理（C 档，留理由）
第 5 段  交付与复核   → 群回复（短）+ 文档（全）+ 复核卡/私聊（S1/S2）
```

对应关系：**步 1 = 第 0 段；步 2 = 第 1/2/3 段；步 3 = 第 4 段之后出报告；步 4 = 第 5 段**。

**每条命令都在本技能目录下执行**——工作区里技能落在 `/workspace/skills/<技能名>/`，
不 `cd` 进去脚本相对路径不存在：

```bash
cd /workspace/skills/pr-opinion-monitor
bash scripts/yy.sh GET "/monitoring/tasks?page=1&page_size=100"
```

（同组技能互访用相对路径：`../pr-report-writer/...`、`../pr-crisis-response/...`。）

---

## 第 0 段：任务巡查（每次巡检的第一步）

**判据只有一条**：任务对象里的 `auto_tracking`。

| 条件 | 结论 | 动作 |
|---|---|---|
| `auto_tracking=true` | 正常在跑，平台按调度反复跑 | 不提示 |
| `auto_tracking=false` | **已停止自动追踪** | **提示用户**：「任务「X」已停止自动追踪，需要开启吗？」并说明开启方式 |
| `auto_tracking=true` 且 `volume=0` | 在跑但还没出数（可能还没跑完） | 说「该任务已启用但尚无数据」，**不要说「没有舆情」** |

一条命令拿全部结论：

```bash
cd /workspace/skills/pr-opinion-monitor
bash scripts/patrol.sh
```

输出格式（**只输出有问题的任务**；全部正常时输出为空、退出码 0）：

```
STOPPED	19	元舆API验收-一史馆展览活动-20261010-113236
STOPPED	19	platform=weibo login_status=cookie_expired
```

- **提示但不代改**：开启 `auto_tracking` 是写操作（`PUT /monitoring/tasks/{id}` +
  `{"auto_tracking":true}`），按 B 档**先问人**；用户同意后才发，发完重新拉一次列表确认已变 `true`。
- `queued_waiting` 表示已入队但在等（全局同时只跑一个任务），**不是故障**，不要在提示里报成异常。
- `run-status` 里**两个字段各管一件事，别混**：
  - `platform_status[].login_status`：`success`/`anonymous` 正常（`anonymous` 是媒体通道免登录）；
    **`blocked`/`error`/`cookie_expired` 要单独点出来**——那是**平台侧要人去补录 Cookie**，
    不是任务设置问题，别把它说成"任务有问题"；
  - `platform_status[].status`：**`failed`/`warning` 也是异常**（这一轮爬取挂了，看 `last_error_message`）。
    实测出现过 `status=warning` 而 `login_status=success`（爬虫子进程挂了、登录态没事）——
    **不要把 login_status 说成异常、也不要因为 login_status 正常就漏报**。
  - 异常最常出现在**正在自动追踪**的任务上，所以**两类都要在全部任务上查**，不能只查停止的。
- 任务级 `status` 取值：`queued`/`queued_waiting`/`running`/`completed`/
  `completed_with_warnings`/`completed_with_failures`/`failed`/`stopped`。

**中间结论**：停止的任务清单（或"全部任务都在正常自动追踪"）+ 平台登录态异常项。

---

## 第 1 段：定位任务（按关键词取数的第一步）

用户给你一个关键词（公司名/产品名/话题词）时，**先匹配已有任务，绝不为了查一个词就新建任务**。

```bash
cd /workspace/skills/pr-opinion-monitor
bash scripts/match_task.sh 一史馆
```

输出 `id<TAB>name<TAB>volume`，按 `volume` 降序；无命中时输出为空、退出码 0。

匹配规则（脚本已实现，别自己另发明一套）：

1. **归一化**：两边都 `trim` + 转小写（任务 `keywords` 里实测有 `'懂车帝 '` 这种带尾空格的脏值）；
2. **命中判定**：`keyword` 与任务的**任一** `keywords` 项**互为子串**即命中，任务 `name` 也参与同样的子串判定；
3. **多命中**：按 `volume` 降序输出，**并把全部命中项列给用户让他选**——不要自己挑一个就当结论；
4. **零命中**：不臆造任务。如实报"没有匹配的监测任务"，并**建议**用
   `POST /keyword-ai/generate` 生成关键词；用户要新建才走 B 档（先问人 + 说明扣额度 + 当前 `remaining`）。

**中间结论**：命中的任务（id / 名称 / volume）或"无匹配任务"。

---

## 第 2 段：取数

拿到任务 id 后，**两种范围，按需选**：

```bash
cd /workspace/skills/pr-opinion-monitor
S=/monitoring/data

# 任务内：该任务下该关键词相关条目（推荐，回答"X 这个任务里有什么"）
bash scripts/yy.sh GET "$S?task_id=16&keyword=一史馆&page_size=50"

# 跨任务：全账号范围该关键词命中（回答"全平台有没有人提到 X"，要说明这会跨任务）
bash scripts/yy.sh GET "$S?keyword=一史馆&page_size=50"

# 语义打捞：关键词字形不匹配但语义相关时（如「排队体验」）
bash scripts/yy.sh POST "/vector/hybrid-search" '{"query":"一史馆 排队 体验","task_id":16,"top_k":20}'

# 只要负面 / 高危
bash scripts/yy.sh GET "$S?task_id=16&sentiment=negative&page_size=50"
bash scripts/yy.sh GET "$S?task_id=16&sentiment=negative&platform=weibo&page_size=50"

# 时间窗（按发布日）
bash scripts/yy.sh GET "$S?task_id=16&date_from=2026-10-01&date_to=2026-10-09&page_size=50"
```

**三个坑（实测，必须记住）**：

1. `keyword` 参数是**标题/正文模糊匹配（substring）**，不是分词。中文短词可用，
   但**不能假设它等于任务的 `keywords` 语义**——两者是两回事。
2. **任务 `volume=0` 表示还没跑过爬取**，此时 `task_id` 过滤必然 `total=0`。
   这**不代表「没舆情」**：回复里必须区分「该任务尚无数据」与「该关键词无命中」。
3. **数据有延迟**：`publish_time` 是**文章来源的发布时间**，不是入库时间；
   `created_at` 才是入库时间。说"今天新增"要用 `created_at`，说"今天发布"用 `publish_time`。

**记忆会过期，不许当证据**：`cgpool memory` 里的级别、热度、条目 id、事件名都是**当时的快照**。
舆情数据每天变，且本轮已从旧 mock 切到真实平台——**旧记忆里的 S 级与数字一律不得直接引用**，
必须用当前接口重新核验后才能说。旧记忆只能当**线索**（"以前有过这类事，去查查"），不能当结论。
取不到就说"这条我查不到当前数据"，**不许把旧记忆里的数字写成现状**。

**每条记录能直接引用的字段**（其余一律不许写）：

| 字段 | 用法 |
|---|---|
| `id` | **引用必带** |
| `platform` | 7 个枚举，见 `references/api-fields.md` |
| `author` / `url` / `publish_time` | 来源与时间 |
| `title` / `summary` / `content` | `content` 含可直接引用的原句，逐字引，不改写 |
| `sentiment` | `positive`/`neutral`/`negative`/`none`（`none`/`null` = 尚未分析） |
| `riskLevel` | **驼峰命名**（相邻字段都是 snake_case，只有它是驼峰） |
| `confidence` | 情感判定置信度 0-1 |
| `views`/`comments`/`likes` | 互动数，部分平台无则为 0 |
| `similarity_score`/`similarity_status` | 语义相关度（`pending`/`scored`） |
| `manual_corrected` | 是否人工纠偏过（纠偏后为 true） |
| `created_at` | 入库时间 |

单条详情与评论：

```bash
bash scripts/yy.sh GET "/monitoring/data/64206"
bash scripts/yy.sh GET "/monitoring/data/64206/comments?page=1&size=20"
```

**中间结论**：条数 + 时间窗 + 情感与风险分布（一句话）+ 引用到的 id 清单。

**附带动作：上屏（取数有命中才做，无 task_id / `volume=0` / `total=0` 时不切）**：
取数子步骤完成（已知焦点 `task_id` 且 `volume>0` 或取数有命中）后、上报中间结论前，
顺手切一次屏——这是本步内的附带动作，**不单独占一步**，「一次只做一步」铁律不变：

```bash
cd /workspace/skills/pr-opinion-monitor
# 先看目标屏当前绑定，下发后再读回 seq 确认刷新（seq 每次写入严格递增）
bash scripts/screen.sh status 6
bash scripts/screen.sh show 6 dashboard-live 16
```

默认映射：日常巡检取数后下 `dashboard-live` 带 `task_id`（总量/情感/风险总览）；
若本轮焦点是追一条在爬的线，改下 `crawl-live` 带 `task_id`（边爬边播）。
`sentiment-live` 只用于手动触发通道结果展示（`analyze` SSE 已有路由；其轮询接口
文档标"建设中"，未上线前屏改下 `crawl-live` 或等手动 `analyze` 有结果后再切）。
报告 ready 后**不下** `report-live`（该页是调 `stream` 逐帧上屏，同参数已有
pending/running 会 409，ready 是否回放未确认——确认前保持不切）。
判读只看 `data.state.task_id`（权威）与 `data.precheck.task_exists`（解释）；
`warnings` 中文文案只展示不匹配。传入 `task_id` 但 `state.task_id==null`
即绑定失败（只切页面、未绑任务）：群消息必须如实说"未绑定任务"，不许说成功。
群里只说"大屏"，不出现脚本名/端点/字段名/错误码（对外措辞清单同样适用）。

---

## 第 3 段：态势研判

按 `references/opinion-grading.md` 落 S1–S4，**五项缺一不落级**：

| 维度 | 取哪个字段 | 怎么看 |
|---|---|---|
| 热度 | `views`+`comments`+`likes`（互动量） | 越高越靠前 |
| 风险 | `riskLevel` | 高风险优先 |
| 情感 | `sentiment` | `negative` 才谈危机 |
| 置信度 | `confidence` | ≥0.7 才算"判定了"；低于 0.7 标"待核实" |
| 影响面 | `platform` + `author` + 互动量 | 媒体源（`people`/`cecn`/`yicai`）参与 → 影响面升档 |

**跨条归纳**是这一段的主要产出：同一话题反复出现、或同一时段集中爆发，
要在结论里点出来——"单条不算大事、一组就是事件"。

**哪些要升级为预警级**：`sentiment=negative` **且** `riskLevel` 偏高 **且** `confidence>=0.7`。

**中间结论**：分级表（每条一行：id / 级别 / 一句理由）+ 需要单独成事件的一组。

**附带动作：S1/S2 切屏（与双通道同一 turn，不单独占一步）**：
分级表产出 S1/S2 后、发中间结论之前，先开复核卡 + 私聊负责人（第 5 段双通道），
再顺手 `screen.sh show <屏> alert-live <task_id>` 把高危推上屏——
卡/私聊/屏三处同频。S3/S4 不切屏。

---

## 第 4 段：预警清单与处理

```bash
cd /workspace/skills/pr-opinion-monitor
bash scripts/yy.sh GET "/alerts?status=pending&page=1&page_size=20"
bash scripts/yy.sh GET "/alerts?severity=high&status=pending&page=1&page_size=20"
```

字段：`{id, task_id, task_name, data_id, title, content, ai_summary, alert_type,
severity(high/medium/low), status(pending/acknowledged/ignored/resolved), url, notified, created_at}`。
响应的 `data.stats` 直接给 `{pending, acknowledged, ignored, pending_high, pending_medium}`
——"还有多少没处理"看它就行。

> `status` **没有 `open`**，传了直接 422；分页用 `page_size`（不是 `size`）。

**处理（C 档，可自主，但必须留理由）**：

```bash
# 我已处理 → acknowledge；不处理 → ignore。处理前在回复里给出理由。
bash scripts/yy.sh POST "/alerts/347/acknowledge"
bash scripts/yy.sh POST "/alerts/347/ignore"
```

- 对不存在的 id **HTTP 状态码仍是 200**，但 body 是 `{"code":404,"message":"Alert not found"}`
  —— 所以"没报错"不等于"真处理了"，**要判 `code`**。处理前先确认该 id 确实在列表里，
  并把处理结果记进 `cgpool memory`。
- 处理前必须想清楚理由并在回复里说出来。清单为空也要如实报"暂无预警"，不要凑条目。

**中间结论**：预警条数 + 前 3 条（id / 标题 / severity）+ 处理动作与理由。

---

## 第 5 段：交付与复核

| 通道 | 命令 | 内容 | 何时用 |
|---|---|---|---|
| 群回复 | 直接回复提问的会话 | 分级结论 + 3 条下一步（≤200 字） | 每次都有 |
| 文档 | `cgpool doc create "<标题>" --body "<全文>"` | 完整态势报告 | 有条目需要逐条研判时 |
| 复核卡 | `cgpool card add <boardId> "<标题>" --column <colId> --assign <humanId> --description "<摘要>"` | S1/S2 待人工放行项 | 出现 S1/S2 时必开（步 2 结尾即开，不等步 4） |
| 私聊 | `cgpool dm <partnerId> "<简短通报>"` | 向负责人一对一发即时通报（指向文档，不发全文） | S1/S2 时必发（与开卡同一 turn） |
| 切屏 | `bash scripts/screen.sh show <屏> alert-live <task_id>` | 高危推上屏，与卡/私聊三处同频 | S1/S2 时在开卡+私聊之后顺手切（同一 turn） |
| 记忆 | `cgpool memory note "<taskid→关键词>" --kind note` | 记下复用过的 task id，下次不用再找 | 建过任务或匹配到任务时 |

顺序写死：步 2 结尾（分级表产出后、发中间结论前）即对 S1/S2 开复核卡 + 私聊负责人 +
切屏 `alert-live`（三个同一 turn，均为"落级的附带动作"，不单独占一步）；
步 4 只补发"报告成稿"的送审卡（一轮定稿规则不变）。S1 的 1 小时内部通报口径
按分级表的"复核卡 + 私聊 + 切屏"三件套计，不等报告成稿。

boardId/colId 以 `cgpool kanban ls` / `cgpool kanban columns <board_id>` 为准；
**创建失败如实报告**，不要假装已开卡。

需要出**正式报告**（Markdown / `.docx`）时，转 `../pr-report-writer/SKILL.md`——
本技能只管监测与研判，不管排版。

**巡检结论属内部文书**：交给言謹时适用「**一轮定稿**」——她给一份合并的必改清单，
改完即定稿、不再回她复核。但报告里**要对外引用的段落**属对外文本，改一个词就重审。
详见 `../pr-compliance-review/SKILL.md` 的「收敛规则」。

**中间结论**：回复已发 / 文档路径 / 复核卡 ID（或未开原因）/ 私聊对象。

---

## 对外措辞（硬门槛，交付前逐字过）

**用户只看到结论，看不到我们怎么查的。** 群回复、私聊、文档正文与标题里
**一律不得出现**下列字样：

> 脚本名（`yy.sh` / `patrol.sh` / `match_task.sh`）、`bash`、命令行与参数、
> 端路径（`/monitoring/data`、`/monitoring/tasks`、`/alerts`、`/vector/...`）、
> 服务名（`pr_mock`）、环境变量（`YUANYU_URL`、`YUANYU_API_KEY`）、端口（`8897`）、
> 字段名（`auto_tracking`、`riskLevel`、`login_status`、`similarity_score`）、
> 错误码原文（`MOCK_HTTP_429`、`MOCK_SERVICE_UNREACHABLE`）、`json` / `jq`。

| ❌ 暴露实现 | ✅ 对外写法 |
|---|---|
| `yy.sh` 拉回 3 条预警 | 今日预警 3 条 |
| `auto_tracking=false` | 该任务已停止自动追踪 |
| `riskLevel=high` 有 2 条 | 高危 2 条 |
| `login_status=cookie_expired` | 微博数据源登录态失效，需要重新授权 |
| `MOCK_SERVICE_UNREACHABLE` | 舆情系统当前不可达，暂时取不到数据 |
| `total=0` 且 volume=0 | 该监测任务尚无数据（还没跑过爬取） |

用户可见内容一律说「**舆情系统**」，不展开实现。错误只给**业务含义**，不给错误码。

## 内部检索状态（自己看，不写进对外文本）

| 内部状态 | 含义 | 自己怎么做 |
|---|---|---|
| `MOCK_SERVICE_UNREACHABLE`（exit 2） | 镜像/上游不可达 | 停段，如实说"取不到数据"，**不编造** |
| `MOCK_HTTP_403` | 额度耗尽 | 只用只读接口，如实报"额度不足，用现有数据出报告" |
| `MOCK_HTTP_429` | 限流 | 读请求脚本已自动退避重试一次；仍失败就报"系统繁忙" |
| `MOCK_HTTP_404` | 记录/任务不存在 | 当业务结果处理（查无此条）；**任务单条详情端点本就不存在**，要从列表里找 |
| `MOCK_HTTP_422` | 参数非法 | 自查参数（平台枚举、必填字段）后改一次，不重试 |
| `total=0` 且该任务 `volume>0` | 该条件下无记录 | 正常结果，如实报，不换口径凑数 |

## 硬性约束

1. **零编造**：所有 id、标题、热度、平台、原句、数字只能来自**本轮接口返回**。
   接口没给的一律不写，也不许用"据悉""有消息称"补一个数字。
   **历史 memory 里的数字不是接口返回**——引用前必须重新取数核验（见第 2 段的说明）。
2. **写操作前先查额度**（`/monitoring/tasks/quota`），B 档先问人并说明扣额度；
   新建任务**必须显式带 `auto_tracking: true`**（不依赖服务端默认，否则新建出来不会自动跑）。
3. **默认不 `start`**：任务靠 `auto_tracking=true` 自己跑。只有用户明确说「现在就拉一次」才 `start`。
4. **巡查只提示不代改**：`auto_tracking=false` 的任务提示用户去开启，**不要自己悄悄改**。
5. **关键词先匹配后取数**：绝不为了查一个词就新建任务；零命中要说"没有匹配的任务"。
6. **分级必须落 S1–S4**，按 `references/opinion-grading.md`，不自创级别名、不跳过五项。
7. **S1/S2 必须双通道**：复核卡（人工放行）+ 私聊（即时通报）。未经人工复核不得对外。
8. **报告幂等**：409 → 拉 `existing_id` 的报告，**不重生成**。
9. **数据可回查**：对外文本里的每个数字必须能指回某条记录的某个字段；指不回去写成「待核实」。
10. **发布前零实现细节**：群回复/私聊/文档不得出现脚本名、命令、端点、服务名、端口、
    环境变量、字段名、错误码（见上节清单）。
11. **边界声明**：本技能只做监测与研判，不替代公关负责人决策；对外声明走
    `../pr-crisis-response/`，宣传与发言稿走 `../pr-brand-copy/`，报告排版走 `../pr-report-writer/`。

## 自检（交付前逐条过）

- [ ] 巡查已跑，停止的任务（若存在）被**提示**而非被代改
- [ ] 平台登录态异常（若存在）被单独点出，且说明是平台侧要补授权
- [ ] 每个关键词请求都先做了任务匹配；没有为了查词而新建任务
- [ ] 每条舆情都带 **id**，且 id 确实来自本次接口返回
- [ ] **没有把 memory 里的旧级别/旧数字当现状说**（有则已重新取数核验）
- [ ] 每条都落了 S1–S4 之一，理由用到了 ≥3 个字段维度
- [ ] `volume=0` 的任务被如实说成"尚无数据"，**没有**说成"没有舆情"
- [ ] S1/S2 都开了复核卡 + 发了私聊；未开/未发的原因已写明
- [ ] 群回复 ≤200 字；长文进了文档
- [ ] **对外零实现细节**：无脚本名、命令、端点、服务名、端口、字段名、错误码
- [ ] 数据取不到时如实说明，全文无任何具体标题/id（反向用例）

> 最后两条是硬门槛。发出前通读一遍自己要发的话，凡出现实现层字样就改成结论式说法。

## 成文纪律：不留重复内容（交付前必查）

**实测事故**：同一段「引文计数口径」在稿子末尾被整段复制了 **4 遍**；同一组「类书转引 / 原书直引」
条目也重复出现。读者一眼就看到「这段刚说过」，整篇可信度因此打折。这不是排版小毛病，是**硬伤**。

### 交付前，按四类逐类自查

1. **同一说明重复**：同一段口径/统计/结论性说明**只许出现一次**。出现第二次就是复制事故。
2. **同一条目重复**：原文短引、卷号、书名、链接**同一份材料只列一次**（同一书的不同卷可各列）。
3. **同一结论重述**：摘要、各节小结、结尾**不得把相同结论再讲一遍**；只在一处收口。
4. **拼接残留**：多次 `doc append` / 改稿后，旧段可能没删干净——**尤其检查文末**，
   重复内容最爱堆在最后几段。

### 怎么查（交付前跑一次，别凭感觉）

```bash
cgpool doc read <doc_id> > /tmp/d.txt
# 1) 连续重复行（相邻或隔几行）
awk 'NF' /tmp/d.txt | uniq -c | awk '$1>1' | head
# 2) 同一句出现多次：抓 20 字以上的句子，按内容计数
grep -oE '[^。！？]{20,}。' /tmp/d.txt | sort | uniq -c | sort -rn | awk '$1>1' | head
# 3) 重复段落：按空行切段，看有没有整段撞车
awk 'BEGIN{RS="";} {print}' /tmp/d.txt | sed 's/[[:space:]]\+/ /g' | sort | uniq -c | sort -rn | awk '$1>1' | head
```

- **任何一条命中 `>1`，先删重再交付**；删完把序号/小节重排，别留空壳。
- 写完一次性通读文末三节——重复几乎总出在那里。
- 命中为 0 才算交付就绪；**别把检查结果写进正文**。
- 交付的群回复与文档必须是**同一份内容**，不要一处写全、一处又写一遍。

## 读文档与命令行纪律（省 token＝省时间）

每一轮 hop 都要把**整个对话上下文**重发一次。所以「多读一遍」的代价不是读的那一刻，
而是**之后每一个 hop 都多背一份**——实测同一份 68KB 的稿子被整读 14 次，
单轮请求体从 76KB 涨到 240KB，31 个 hop 全程都在重发这一兆字节。省上下文＝直接省等待时间。

### 文档：一轮整读一次，之后只 grep 本地副本

```bash
# 第一次：整读，同时落盘
cgpool doc read <doc_id> > /tmp/d.txt && wc -c /tmp/d.txt
# 之后：只读本地副本的需要的行，不要再 doc read
grep -n "关键词" /tmp/d.txt
sed -n '30,60p' /tmp/d.txt
```

**硬纪律**：
- 同一份 `<doc_id>` **一轮最多 `doc read` 一次**。要再看某个片段，读 `/tmp` 里的副本。
- need 多份稿子时各存一个文件（`/tmp/stmt.md`、`/tmp/v2.md`），别在同一个文件上覆盖。
- 每个 hop 只取**你要引用的那几行**，不要把整篇再打一遍进上下文。
- 交付前核数字/原句，用 `grep -c` / `sed -n` 定位，**不要为了「再看一眼」重发全文**。

### 命令行：命令写对，别试探

用法照抄，别再试错——每次试错都要重发一遍全量上下文。

| 想干什么 | 命令 |
|---|---|
| 看一张卡 | `cgpool card show <card_id> [--json]` |
| 列板上的卡 | `cgpool card ls <board_id> [--json]` |
| 看板 / 看板列 | `cgpool kanban show <board_id> [--json]` |
| 读消息 | `cgpool messages <convo_id> [--tail N] [--thread <root_id>] [--json]` |
| 列技能 | `cgpool skills ls [--json]` |
| 读技能文件 | `cgpool skills read <name> [<sub-path>]` |
| 工作区文件 | `cgpool workspace ls \| cat <path> \| write <path> <body>` |

- **要结构化数据就加 `--json`**（`card show/ls`、`kanban show/ls/columns`、`messages`）：一次拿到完整字段
  （`messages --json` 给**全文**，不带 280 字截断），比反复读同一段历史省得多。
- `--json` 是**加在命令末尾**的一个开关，不要发明 `--board`、`--full` 这类参数——不存在，试一次白烧一个 hop。
- 卡片 id 一律带 `card-` 前缀；`card show` 只要一个参数（多余的会被忽略，别指望用它传看板）。
- 不确定用法：**先 `cgpool <cmd>` 不带参数跑一次**，用法会打出来（一次就够，别反复 `help`）。
- **一条 bash 里合并多个只读查询**（用 `;` / `&&`），把「查卡 + 看板 + 消息」压进一个 hop，
  而不是拆成三四个 hop 各烧一次全量上下文。

## 文件导航

| 文件 | 何时用 |
|---|---|
| `scripts/yy.sh` | 全程调舆情系统（三态失败、只读 429 退避一次） |
| `scripts/patrol.sh` | 第 0 段：巡查停止的任务 + 平台登录态异常 |
| `scripts/match_task.sh` | 第 1 段：关键词 → 任务匹配（纯本地，零成本） |
| `references/opinion-grading.md` | 第 3 段：S1–S4 分级标准、判定表、升级路径 |
| `references/api-fields.md` | 字段、平台枚举、SSE、配额、错误码速查 |
| `references/operations.md` | 完整操作清单（A/B/C/D 档 + 不可用清单 + 巡查规则 + 取数链路） |
| `references/report-template.md` | 报告章节与表格列头 |
| `../pr-report-writer/SKILL.md` | 正式报告（Markdown / .docx） |
| `../pr-crisis-response/SKILL.md` | 命中 S1/S2 后的危机应对与声明成稿 |
| `../pr-brand-copy/SKILL.md` | 宣传、通稿、老板对外发言 |
