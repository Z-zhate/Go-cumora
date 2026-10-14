---
name: pr-report-writer
description: 舆情报告成稿与交付。当用户提出「生成舆情报告」「出日报/周报/月报/专报」「把舆情数据整理成报告」「要一份可下载的报告（Word/文档）」时使用。报告里的每个数字都必须能回查到舆情系统或报告结构化字段，数据不足的章节留空并写明，禁止编造；成稿后按文档 / 附件 / 群摘要三路交付。
---

# 舆情报告成稿与交付（pr-report-writer)

三段：**取数 → 生成 → 排版交付**。报告是给人看的，不是把接口数据打印出来。

> **数据不足的章节写"数据不足，本节留空"，不许补写。**
> 每个数字都要能回查——指不回去的写成「待核实」。

章节模板、字段词表、表格列头在 `../pr-opinion-monitor/references/report-template.md`
（取自 `docs/参考文档/` 的三份真实报告）。**先读它再动笔。**

## 在步进流程里的位置

日报的步进流程由 `../pr-opinion-monitor/SKILL.md` 定义（4 步），本技能**只负责第 3、4 步**：

- **步 3 出报告**：本技能的 §2 生成 + §3 排版 → 存入 `cgpool doc create`。
- **步 4 交付**：本技能的 §4 三路交付（`.docx` / 群摘要 / 成稿开复核卡送审言謹）。

**要外发时**：报告本身是内部文书（一轮定稿），但**将对外引用的段落**属对外文本
（改一个词就重审）——见 `../pr-compliance-review/SKILL.md` 的「收敛规则」。

**纪律**：被叫到时**只做这段**。不要在步 3 顺手把步 4 的交付也做了，更不要回头重跑
`patrol.sh` 或重新取一遍数（那是步 1/2 的事，重复做既慢又会让数字前后不一致）。
做完发一条中间结论（文档标题 + 用了哪条路径 + 数据缺口）就停。

## 工作流总览

```
§1  取数     → /dashboard/* + /monitoring/data + /alerts + /vector/topics
§2  生成     → 优先 POST /reports/stream 拿平台结构化 content；兜底自己按模板成文
§3  排版     → Markdown 表格（列头按 report-template.md）
§4  交付     → 三路：cgpool 文档 / .docx 附件 / 群内摘要
```

**每条命令都在本技能目录下执行**（工作区路径是 `/workspace/skills/<技能名>/`）。

---

## §1 取数

报告的数据源只有两个：**平台自己生成的报告**（优先）与**自己聚合的原始条目**（兜底）。

```bash
cd /workspace/skills/pr-opinion-monitor

# 大盘（声量 / 情感 / 风险 / 来源分布）
bash scripts/yy.sh GET "/dashboard/overview"
bash scripts/yy.sh GET "/dashboard/trends"
bash scripts/yy.sh GET "/dashboard/insights"

# 原始条目（按任务 / 情感 / 平台 / 时间窗）
bash scripts/yy.sh GET "/monitoring/data?task_id=16&date_from=2026-10-01&date_to=2026-10-09&page_size=200"

# 预警
bash scripts/yy.sh GET "/alerts?status=pending&page=1&page_size=50"

# 话题分布（热词与子话题）
bash scripts/yy.sh POST "/vector/topics"

# 已有报告（先看有没有现成的，别重复生成）
bash scripts/yy.sh GET "/reports?page=1&page_size=20"
```

**先查有没有现成报告**：同类型的日/周/月报按天幂等，可能已经有人生成过。
`GET /reports` 列表里有就**直接用**（`GET /reports/{id}` 拿 `content`），不要重生成。

**时间窗与口径必须记下来**（写进报告表下）：

- 说"今天新增"用 `created_at`（入库时间），说"今天发布"用 `publish_time`（文章来源发布时间）——
  **两者不同**，报告里要写明用的是哪个。
- 情感采用门槛：`confidence >= 0.7`；低于门槛或 `sentiment=null` 的写成"尚未完成情感判定"。

**中间结论**：时间窗 + 任务范围 + 数据源（平台报告 id / 自聚合）+ 可用条目总数。

## §2 生成

### 优先：走平台的 SSE 报告接口

```bash
bash scripts/yy.sh POST "/reports/stream?type=daily&task_id=16&date_from=2026-10-08T00:00:00&date_to=2026-10-08T23:59:59"
```

- 事件序列：`report.created` → `report.progress` → `report.output_text.delta` → `report.completed`。
- **`report.output_text.delta` 是原始 JSON 文本增量**，要**累加完再解析**，不要边收边解析。
- `report.completed` 里带 `report_id`，拿它 `GET /reports/{id}` 取结构化 `content`。
- **章节顺序以 `content.chapter_meta` 为准**（实测：舆情综述 → 趋势与平台 → 预警与风险 → 研判建议），
  **不要自己重排**。
- 数字对不上时用 `POST /reports/{id}/verify`（SSE：`scan → review → repairing → completed`）。
- `type=topic` 必须带 `event_description`（≥20 字）；月报必须传 `task_ids=1,2,3`。
- **幂等**：同参数已有 pending/running 报告 → **409**，`existing_id` 嵌在 body 的 `detail` 里
  （`{"detail":{"message":"...","existing_id":333}}`）→ `GET /reports/{existing_id}` 拉已有的，**不要重生成**。
- **报告会失败，也会长时间停在 `running`**：实测同一天有连续的 `failed`，也有一份
  `running` 停了 10 分钟以上。所以**先看 `GET /reports` 有没有 `ready` 的现成报告**；
  轮询几次仍 `running` 就先干别的，`failed` 或久等不来才走兜底自撰路径——**别死等**。

平台报告 `content` 里的可用字段（完整结构见 `../pr-opinion-monitor/references/api-fields.md`）：

```
overview{total_volume, volume_change_pct, sentiment_distribution{...}}
narrative{overview, trend, risk, outlook}
daily_trends[], top_contents[], event_clusters[], negative_highlights[]
platform_distribution{by_category{news{...}, social{...}}, by_platform}
alerts[], references[{id, seq, url, title, quote}], chapter_meta[], content_version, narrative_title
```

> **`narrative` 每条论断都带 `{{ref:N}}`，`N` 指向 `references[].seq`**（不是数组下标）。
> 引用平台的结论时**必须把 ref 解开**落到 `references[N]` 的 `id`/`url`/`quote`；
> 照抄 narrative 却丢掉 ref，结论就不可回查了——那是本技能的第一条硬约束。

### 兜底：自己按模板成文

平台报告拿不到时（额度/失败/无现成报告），按 `../pr-opinion-monitor/references/report-template.md`
的九章骨架成文，**用 `§1` 取到的原始聚合数据**。兜底时必须更严格：

- 每条数字标来源：`（来源：舆情系统条目 <id>）` 或 `（来源：大盘统计）`；
- 章节里没有对应数据的 → 写"**数据不足，本节留空**"，**不许**用行业常识补；
- 平台不提供的维度（**地域**、**转载量**、**视频号/公众号**）→ 留空并写明"数据源不提供"。
  详见 `report-template.md` 的字段词表。

参考的产出规格（方法取自 `AlterLab-IEU/AlterLab-FC-Skills` 的 `pra/report-generator` 的
"每个洞察必须连着一条建议、指标没有基准就没有意义"）：

- **每个指标都要有对照**：与上期比、与同任务其他平台比、与阈值比。孤立的数字不写。
- **每个洞察都要落到"所以呢"**：不只说"负面 3 条"，还说"集中在 X 话题，建议 Y"。
- **诚实报告不达预期**：没有负面就说没有，不要说"整体平稳向好"这类无信息量的话。
- **虚荣指标必须配实质指标**：`views` 高但零评论零点赞，要写"曝光有、互动无"。

**中间结论**：走的是平台报告还是自撰 + 章节清单 + 每个数字的来源映射。

## §3 排版

Markdown 表格的列头按 `../pr-opinion-monitor/references/report-template.md` 的约定
（与 `docs/参考文档/` 的真实报告一致）：

| 用途 | 列头 |
|---|---|
| 信源条目表 | `序号 \| 信源 \| 标题 \| 转发量 \| 发文时间 \| 情感倾向` |
| 事件表 | `序号 \| 舆情事件 \| 舆情热度 \| 重点媒体` |
| 观点聚类表 | `序号 \| 观点 \| 观点占比 \| 代表信息` |
| 热词表 | `序号 \| 热词 \| 词频` |
| 平台分布表 | `排名 \| 名称 \| 信息数据 \| 占比` |

**取不到对应字段的列直接删掉整列**，不要留空列，也不要换个名字硬填。

排版纪律：

- 每章第一句是**判断**，后面才是支撑数据。
- 表下写一行**口径说明**（时间窗、热度分档规则、数据来源）。
- 报告正文里**不出现端点、字段名、脚本名、错误码**（见 SKILL.md 的对外措辞节）。

## §4 交付（三路）

### 1. cgpool 文档（Markdown）

```bash
cgpool doc create "<标题>" --body "<Markdown 全文>"
```

### 2. `.docx` 附件

把报告整理成下面这个 JSON 结构，喂给脚本（**结构定义见
`../pr-opinion-monitor/references/report-template.md` 第六节**）：

```bash
cd /workspace/skills/pr-report-writer

cat <<'JSON' | python3 scripts/docx_report.py
{
  "title": "中国第一历史档案馆舆情日报",
  "date": "2026-10-10",
  "sections": [
    {
      "heading": "一、舆情综述",
      "paras": ["本期共 182 条，其中负面 1 条。数据来源：舆情系统；时间窗 2026-10-09。"],
      "tables": [
        {"columns": ["序号", "热词", "词频"], "rows": [["1", "中国", "35564"]]}
      ]
    }
  ],
  "footer": "数据来源：舆情系统"
}
JSON
```

脚本把生成的 `.docx` **绝对路径**打印到 stdout，用 `cgpool doc` 之外的通道交付时
（如私聊附件）直接用这个路径。Markdown 版本用同结构喂 `scripts/md_report.py`。

- 两个脚本都从 **stdin** 读 JSON，输出路径写 stdout，错误写 stderr 且退出码非 0。
- `sections[].tables[].columns` 长度必须与每行 `rows[]` 一致（脚本会校验）。
- 需要 `.xlsx` 数据表时用 `scripts/xlsx_table.py`（同结构，只导表格）。

### 3. 群内摘要

≤200 字，只有结论与下一步；长文进文档，不要塞进群聊。

```
【舆情日报 2026-10-10】
声量 182 条（较上期 +219%），负面 1 条，预警 3 条（高危 2）。
焦点：<一句话话题>；风险：<一句话>。
建议：<1–3 条动作>。
全文：<文档标题>
```

**记忆留痕**：

```bash
cgpool memory note "舆情日报 2026-10-10 已出，来源=平台报告 <report_id>，文档=<标题>" --kind note
```

**中间结论**：文档路径 + `.docx` 路径 + 群摘要已发 + 复核卡 id。

**送审**：三路交付完成后，报告成稿开复核卡送 `yanjin` 审核——**每个产出都送审**，高危项在卡里点名；判定回来逐条改完一次性回送，一轮重审。

---

## 对外措辞（硬门槛，交付前逐字过）

报告正文、群摘要、私聊里**不得出现**：脚本名（`yy.sh`、`docx_report.py`）、`python3`、
命令行与参数、端路径（`/monitoring/data`、`/reports/stream`）、服务名（`pr_mock`）、
端口（`8897`）、环境变量、字段名（`riskLevel`、`similarity_score`、`total_volume`）、
错误码原文（`MOCK_HTTP_409`）、`json`。

| ❌ 暴露实现 | ✅ 对外写法 |
|---|---|
| `/reports/stream` 拿到的 content | 舆情系统生成的报告 |
| `total_volume=182` | 本期声量 182 条 |
| `riskLevel=high` 2 条 | 高危 2 条 |
| `volume_change_pct=219.3` | 较上期增长 219% |
| `publish_time` 为空 | 该条未提供发布时间 |

对外一律说「**舆情系统**」，不展开实现。

## 硬性约束

1. **零编造**：报告里的每个数字、每条结论都要能回查到 `GET /monitoring/data` 的某条记录、
   `GET /dashboard/*` 的某个字段，或平台报告 `content` 的某个字段。
   指不回去的写「待核实」，**不许**补写。
2. **数据不足就留空**："数据不足，本节留空"是合格产出，编造是不合格产出。
3. **平台不提供的维度不留空列、不硬填**：地域、转载量、视频号/公众号——写"数据源不提供"。
4. **章节顺序以 `chapter_meta` 为准**（走平台报告时）。
5. **报告幂等**：`POST /reports` 拿 409 → 从 `detail.existing_id` 取 id 拉已有报告，**不重生成**。
6. **`confidence < 0.7` 不加情感结论**：写"尚未完成情感判定"。
7. **时间口径要写清**：用的是 `publish_time`（发布）还是 `created_at`（入库）。
8. **每个指标配对照**，每个洞察配建议，不写无信息量的套话。
9. **对外零实现细节**：报告/摘要/私聊不得出现脚本名、命令、端点、端口、字段名、错误码。

## 自检（交付前逐条过）

- [ ] 先查了 `GET /reports` 有没有现成报告，没有才生成
- [ ] 走平台报告时以 `chapter_meta` 排章节；兜底成文时按九章骨架
- [ ] 抽 3 个数字核对过：都能指回某条记录或某份报告的字段
- [ ] 数据不足的章节写了"数据不足，本节留空"，**没有**补写
- [ ] 平台不提供的维度（地域 / 转载量 / 视频号公众号）已写明"数据源不提供"
- [ ] 时间窗与时间口径（发布 vs 入库）在表下写清
- [ ] 情感结论只用 `confidence >= 0.7` 的条目
- [ ] 每个指标有对照、每个洞察有建议
- [ ] 表格列头与 `report-template.md` 一致；无字段的列已整列删除
- [ ] 三路交付都做了（文档 / `.docx` / 群摘要）；未做的写明了原因
- [ ] **对外零实现细节**：无脚本名、命令、端点、端口、字段名、错误码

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
| `../pr-opinion-monitor/references/report-template.md` | 章节模板、字段词表、列头、报告 JSON 结构 |
| `../pr-opinion-monitor/references/api-fields.md` | 端点、字段、SSE、配额速查 |
| `scripts/docx_report.py` | 生成 `.docx` 附件（stdin JSON → stdout 路径） |
| `scripts/md_report.py` | 生成 GFM Markdown（供 `cgpool doc create`） |
| `scripts/xlsx_table.py` | 生成 `.xlsx` 数据表 |
| `../pr-opinion-monitor/SKILL.md` | 取数（任务匹配、巡查、分级） |
| `../pr-compliance-review/SKILL.md` | 报告对外发布前的合规复核（言謹） |
