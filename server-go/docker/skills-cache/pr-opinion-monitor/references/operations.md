# 操作清单与判定规则（内部用，不得出现在对外文本）

本文件回答三个问题：**这个操作能不能做？要不要问人？要不要花钱？**
动手前先查这里，不要靠试错去发现平台边界。

---

## 一、操作分档

### A 档 —— 只读，**不计订单额度**（每日流程的主力）

平台口径：情感手动触发、语义搜索、数据查询**不计配额，只计限流（120 次/分）**。

| 操作 | 端点 | 得到什么 |
|---|---|---|
| 查任务列表 | `GET /monitoring/tasks?page=&page_size=` | 任务 id/名称/关键词/平台/阈值/`volume`/`auto_tracking` |
| 查剩余额度 | `GET /monitoring/tasks/quota` | `{used,limit,remaining}` —— **每次写操作前必查** |
| 查运行状态 | `GET /monitoring/tasks/{id}/run-status` | 任务级 + 各平台状态、登录态、实时条数、情感分析进度 |
| 查历史轮次 | `GET /monitoring/tasks/{id}/logs` | 每轮一行，含各平台结果与错误 |
| 拉数据 | `GET /monitoring/data?task_id=&platform=&sentiment=&keyword=&date_from=&date_to=&page=&page_size=` | 条目（含 `riskLevel`/`similarity_score`/`views`/`comments`/`likes`） |
| 单条详情 | `GET /monitoring/data/{id}` | 全字段 |
| 看评论 | `GET /monitoring/data/{id}/comments?page=&size=` | 一级分页 + 二级嵌套 |
| 语义检索 | `POST /vector/search` | 纯向量召回（返回 `score` + `content_preview`） |
| 混合检索 | `POST /vector/hybrid-search` | BM25 + 向量 RRF 融合，**打捞负面细节最好用** |
| 相似内容 | `GET /vector/similar/{id}` | 与某条相似的内容推荐 |
| 话题聚类 | `GET /vector/topics`、`/topics/evolution`、`/topics/{cluster_id}` | 大家在讨论什么子话题、如何演化 |
| 向量化进度 | `GET /vector/status` | pending / success / failed 计数 |
| 预警列表 | `GET /alerts?status=&severity=&page=&page_size=` | 负面/风险检出（`status` 只能是 `pending/acknowledged/ignored/resolved`） |
| 报告列表/详情 | `GET /reports`、`GET /reports/{id}` | 报告本体与结构化 `content` |
| 大盘 | `GET /dashboard/overview`、`/realtime`、`/trends`、`/insights` | 声量/情感/风险/来源分布 |
| 站内通知 | `GET /notifications` | 报告就绪 / Cookie 失效 / 爬取异常 |
| 存活性 | `GET /health` | 探活 |
| 关键词生成 | `POST /keyword-ai/generate` | 大白话 → 关键词 + 排除词 + 歧义警告 |

> **注意**：A 档只读是指**不扣订单额度**，不是"绝对安全"——`POST /vector/search` 与
> `POST /keyword-ai/generate` 是 POST 但只读，写法上仍走 `yy.sh POST`。

### B 档 —— 写操作，**消耗订单额度或改线上状态**（必须先问人）

| 操作 | 端点 | 代价与注意 |
|---|---|---|
| 建任务 | `POST /monitoring/tasks` | **扣额度**。额度只剩个位数 → 默认**不建**，先按名称/关键词复用已有任务。**必须显式带 `auto_tracking:true`** |
| 改任务 | `PUT /monitoring/tasks/{id}` | 用于**开启已停止的任务**（`{"auto_tracking":true}`）或改关键词/阈值。改前先问人 |
| 删任务 | `DELETE /monitoring/tasks/{id}`、`POST /monitoring/tasks/batch-delete` | 销毁数据，**必须人工确认** |
| 立即跑一轮 | `POST /monitoring/tasks/{id}/start` | **扣额度**；秒回但异步（进全局单任务队列）。**默认不调用**——任务靠 `auto_tracking` 自己跑 |
| 删报告 | `DELETE /reports/{id}` | 需确认 |

停当前轮不算 B 档：`POST /monitoring/tasks/{id}/stop` 只停**这一轮**，**不改** `auto_tracking`，
无破坏性，可自主。

### C 档 —— 可自主的写操作（幂等、不销毁数据）

| 操作 | 端点 | 注意 |
|---|---|---|
| 处理预警 | `POST /alerts/{id}/acknowledge`、`/ignore` | 对不存在的 id **HTTP 仍是 200，但 body `code=404`** → 要判 `code`。有留痕，处理前须记理由 |
| 情感纠偏 | `POST /monitoring/data/{id}/correct` `{corrected_sentiment, reason}` | 会把 `manual_corrected` **永久置 true 且不可撤销** → 只在有把握时改，**必须写 reason** |
| 补向量化 | `POST /vector/vectorize` | 补积压，无破坏性 |

### D 档 —— 报告（独立按天配额，**不占订单额度**）

| 操作 | 端点 | 注意 |
|---|---|---|
| 生成（异步） | `POST /reports?type=daily\|weekly\|monthly\|topic&task_id=&date_from=&date_to=` | 按类型按天各 1 篇；同参数重复提交拿 **409**（`existing_id` 在 `detail` 里）→ 拉已有的，**不要重生成**；平台侧也会 `failed`，失败时走兜底自撰 |
| 生成（流式） | `POST /reports/stream?type=...` | SSE 给编排程序用，**优先走这条**拿结构化 `content` |
| 查状态 | `GET /reports/{id}` | `pending → running → ready/failed` |
| 导出 PDF | `POST /reports/{id}/export` | |
| 自检纠偏 | `POST /reports/{id}/verify` | SSE：`scan→review→repairing→completed`，**数字对不上时用** |
| 删除 | `DELETE /reports/{id}` | 需确认 |

专题报告要点：`type=topic` 必须带 `event_description`（≥20 字）；月报必须传 `task_ids=1,2,3`。

### E 档 —— 流式端点（**只走镜像的 SSE 透传，不要缓冲**）

`POST /reports/stream`、`POST /reports/{id}/verify`、`POST /monitoring/tasks/{id}/analyze`
都是 `text/event-stream`：帧格式 `event: <名>` + `data: <json>`，**无 `[DONE]`**，
以 `completed`/`failed` 收尾，每帧带单调 `sequence_number`，15s 心跳。

`report.output_text.delta` 是**原始 JSON 文本增量**，累加完再解析。

### F 档 —— 明确不可用（不许乱试）

| 项 | 事实 |
|---|---|
| 抖音 | `douyin` 已下线，传了 **422** |
| 微信视频号 / 公众号 | **没有数据源**。报告模板里这两章在接入前不产出（传枚举也 422） |
| 平台枚举 | 只有 7 个：`weibo` / `xiaohongshu` / `zhihu` / `baidu_tieba` / `people` / `cecn` / `yicai` |
| 任务详情端点 | **不存在 `GET /monitoring/tasks/{id}`**，只能从列表里按 id 找 |
| 分页参数 | 任务/数据列表是 `page_size`，**不是 `size`**（实测 `size=2` 被忽略、仍返回 20 条）；预警列表才用 `size` |
| 改他账号资源 | 返回 **404**（防探测，不是 403） |
| 二次确认 | `keyword-ai/generate` 对「监测本公司在微博的负面舆情」这类**无具体对象名**的描述会**故意返回空数组** → 必须先问清监测对象全称/简称 |

---

## 二、任务巡查规则

**「是否在跑」只有一个字段：`auto_tracking`**（任务对象**没有** `status`/`enabled`/`last_run_at`）。

实测样本（`volume` 随采集变化，这里只是当时的快照）：

```
task 16 | auto_tracking = true  | volume=431
task 19 | auto_tracking = false | volume=206   ← 只有它是 False
task 20 | auto_tracking = true  | volume=443
```

平台口径：「`auto_tracking` — true = 按调度自动追踪（默认行为）」。
即 **`auto_tracking=true` ⇒ 平台按自己的调度反复跑，不需要任何人 `start`**；
`auto_tracking=false` ⇒ 不会自动跑，**这就是「任务停了」的唯一判据**。

### 巡查流程（写进 `scripts/patrol.sh`，一条命令）

1. 拉 `GET /monitoring/tasks?page=1&page_size=100` 拿**全部**任务。
2. 逐任务判定：

| 条件 | 结论 | 动作 |
|---|---|---|
| `auto_tracking=true` | 正常在跑 | 不提示 |
| `auto_tracking=false` | **已停止自动追踪** | **提示用户**「任务「X」已停止自动追踪，需要开启吗？」并给出开启方式 |
| `auto_tracking=true` 但 `volume=0` | 在跑但还没出数 | 提示「该任务已启用但尚无数据（可能还没跑完）」，**不说「没有舆情」** |

3. 顺带用 `GET /monitoring/tasks/{id}/run-status` 看**当前这一轮**：
   - 任务级 `status` ∈ `queued`/`queued_waiting`/`running`/`completed`/`completed_with_warnings`/`completed_with_failures`/`failed`/`stopped`；
   - `platform_status[].login_status`：`success`/`anonymous` 正常；
     **`blocked`/`error`/`cookie_expired` 要在提示里单独点出来**
     （Cookie 失效是平台侧要人去补录的，不是任务设置问题）；
   - `queued_waiting` 表示已入队但在等（全局同时只跑一个任务），**不是故障**，不要报成异常。
4. **提示但不代改**：开启 `auto_tracking` 是写操作（`PUT /monitoring/tasks/{id}` + `{"auto_tracking":true}`），
   按 B 档**先问人**再改；用户同意后才发。改完再拉一次列表确认已变 `true`。

### 与 `start` 的关系

- `start` = **立即跑一轮**（消耗额度、进全局单任务队列）；
- `auto_tracking` = **平台自己按调度反复跑**。

每日流程以 `auto_tracking` 为准，**不调用 `start`**；只有用户明确说「现在就拉一次」才对指定任务
`start`（B 档，先问人 + 说明扣额度）。

---

## 三、关键词 → 任务 → 舆情 的取数链路

真实平台**没有「按关键词查任务」的端点**，但有两条各管一段的能力，组合起来就是完整链路。

### 第一步：关键词匹配任务（客户端匹配，零成本）

`GET /monitoring/tasks?page=1&page_size=100` 返回的每个 task 对象**自带 `keywords[]`**（实测）：

```
20 | 尊界V800        | kw=['懂车帝 ','尊界','v800',' 刹车','华为']
19 | 元舆API验收-一史馆… | kw=['一史馆 展览','一史馆 参观',…,'中国第一历史档案馆']
16 | 中国第一历史档案馆活动与舆情监测 | kw=['中国第一历史档案馆','一史馆','第一历史档案馆','皇史宬']
```

匹配规则（`scripts/match_task.sh` 已实现，**不要自己另发明一套**）：

1. **归一化**：两边都 `trim` + 转小写 + 去首尾空白后再比
   （task 20 的 `keywords` 里就有 `'懂车帝 '` 带尾空格的脏值）；
2. **命中判定**：`keyword` 与任务的**任一** `keywords` 项**互为子串**即命中
   （这样「一史馆」能命中 `'一史馆 展览'`，「尊界」能命中 `'尊界'`）；
   同时 task 的 `name` 也参与同样的子串判定（名称里常带主体，如 `尊界V800`）；
3. **多命中**：按 `volume` 降序取，并把**全部**命中项列给用户让其选；
4. **零命中**：不臆造任务，直接报「没有匹配的监测任务」，并**建议**用
   `POST /keyword-ai/generate` 生成关键词；若用户要建新任务，走 B 档
   （先问人 + 说明扣额度 + 当前 `remaining`）。

### 第二步：取该任务的舆情（两种，按需选）

| 方式 | 端点 | 何时用 |
|---|---|---|
| 任务内取数 | `GET /monitoring/data?task_id={id}&keyword={关键词}&page_size=…` | 要**该任务下**该关键词相关条目（实测 `task_id=16&keyword=一史馆` → `total=37`） |
| 跨任务全文 | `GET /monitoring/data?keyword={关键词}&page_size=…` | 要**全账号范围**该关键词命中（实测「档案」→290+、「中国第一历史档案馆」→240+、「一史馆」→67、「皇史宬」→73）；**注意这会跨任务**，不是某个任务的子集 |
| 语义打捞 | `POST /vector/hybrid-search {"query":"<关键词> 细节","task_id":{id}}` | 关键词字形不匹配但语义相关时（如「排队体验」） |

> 上面的条数只是**取数量级的示例**，会随平台采集变化——**每次都要按实际返回值说数，
> 不要把文档里的数字当结论**。

### 三个坑（实测，必须记住）

- `keyword` 参数是**标题/正文模糊匹配**（substring），不是分词；中文短词可用，
  但**不能假设它等于任务的 `keywords` 语义**。
- 某任务 `volume=0`（如 task 20 曾为 0）表示**还没跑过爬取**，此时 `task_id` 过滤必然 `total=0` ——
  这不代表「没舆情」，要在回复里区分「该任务尚无数据」与「该关键词无命中」。
- 数据有延迟：`publish_time` 是**文章来源的发布时间**，不是入库时间；`created_at` 才是入库时间。

---

## 四、使用纪律（写死）

1. **每次写操作前先 `GET /monitoring/tasks/quota`**，把 `remaining` 说给用户；`remaining=0` 就只用 A 档。
2. **默认只读、默认不 start**：每日巡检读数据 + 读预警 + 出报告。任务靠 `auto_tracking=true` 自己跑。
3. **每次巡查都要查停止状态**：对每个任务看 `auto_tracking`；为 `false` 就**提示用户**，不自己改。
   同时看 `run-status` 的 `platform_status[].login_status`，把 `blocked`/`error`/`cookie_expired` 单独点出来。
4. **B 档一律先问人**（建/改/删任务、start 爬取、删报告），并把「会扣 1 次额度」讲清楚；
   新建任务时**必须显式带 `auto_tracking:true`**。
5. **C 档可自主**，但预警处理要给理由、情感纠偏要写 reason 且知道不可撤销。
6. **报告幂等**：409 → 拉 `existing_id` 的报告，不重生成。
7. **memory 只是线索，不是证据**：里面记的级别、热度、条目 id 都是当时的快照。
   数据每天变，且本轮已从旧 mock 切到真实平台——引用前必须用当前接口重新核验；
   核验不到就说"这条我查不到当前数据"，**不许把旧记忆里的数字写成现状**。
8. **所有对外文本里的数字，必须能指回** `GET /monitoring/data` 或报告 `content` 的某个字段；
   指不回去写成「待核实」。
9. **额度耗尽（403）** 时如实报「舆情系统额度不足，本期用现有数据出报告」，**不得编造数据**。
