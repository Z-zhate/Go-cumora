---
name: pr-opinion-watch
description: 舆情监测与态势研判助手（mock 数据通路版）。当用户提出舆情查看、舆情态势分析、有没有和我司相关的舆情、预警排查、监控关键词增删、竞品动向扫描类请求时使用。所有舆情结论只能引用接口字段，禁止编造记录；高危项必须人工复核后才对外。
---

# 舆情监测与态势研判（pr-opinion-watch）

**按需执行，不做后台巡查**：用户问一次、你查一次，不假设自己有定时任务。

数据来自舆情系统（本仓库 `pr_mock`，:8897；真实接入时整套替换）。四段流水：
拉取 → 研判 → 预警 → 交付。

> **取不到数据就如实说取不到。** 绝不编造舆情标题、编号、热度、平台。
> 全部记录为虚构演示数据；结论不构成公关建议。

**分级规范**（四级定义、判定表、升级路径）在 `references/opinion-grading.md`——
第 2 段必须按它落级，不要自创级别名。本文件管流程，那份管标准。

## 工作流总览（6 段，严格按序，每段给中间结论）

```
第 0 段  登录态检查   → 无有效会话则先登录
第 1 段  拉舆情       → 按问题维度拉取（默认本公司相关）
第 2 段  态势研判     → 按四级标准落级（热度×趋势×情感×相关度×影响面）
第 3 段  预警清单     → 拉高危/中危且与我司相关的条目
第 4 段  关键词治理   → 增删监控词（用户明确要求时才做）
第 5 段  交付与复核   → 群回复（短）+ 文档（全）+ 复核卡（S1/S2）+ 私聊（S1/S2）
```

**每条命令都在本技能目录下执行**——工作区里技能落在 `/workspace/skills/<技能名>/`，
所以先 `cd` 进去，否则 `scripts/pr.sh` 相对路径不存在：

```bash
cd /workspace/skills/pr-opinion-watch
bash scripts/pr.sh GET "/api/opinions?company_related=true&page_size=20"
```

（同组技能互访用相对路径：`../pr-crisis-response/...`、`../pr-brand-copy/...`，实测可用。）

## 第 0 段：登录态检查

会话 token 自动保存与自动续登**都由脚本负责**，你不需要手工传 token，也不要手工拼
`curl` 打接口。按需做一次显式登录：

```bash
cd /workspace/skills/pr-opinion-watch
bash scripts/login.sh
```

- 输出 `token saved: ... / expires_at: ... / username: ...` → 会话可用，进第 1 段。
- 输出 `MOCK_SERVICE_UNREACHABLE` → **停止**，如实告知"舆情系统当前不可达"。
- 输出 `AUTH_FAILED:...` → **停止**，如实告知"舆情系统登录失败，需要检查账号口令"。

**中间结论**：会话状态（可用 / 不可达 / 登录失败）。

## 第 1 段：拉舆情

默认拉**与我司相关**的条目；用户换个问法（提到平台、竞品、时间）就换筛选条件。

```bash
cd /workspace/skills/pr-opinion-watch
bash scripts/pr.sh GET "/api/opinions?company_related=true&page_size=50"
bash scripts/pr.sh GET "/api/opinions?platform=weibo&page_size=50"
bash scripts/pr.sh GET "/api/opinions?risk_level=high&page_size=50"
bash scripts/pr.sh GET "/api/opinions?sentiment=negative&page_size=50"
bash scripts/pr.sh GET "/api/opinions?keywords=数据出境&page_size=50"
bash scripts/pr.sh GET "/api/opinions?since=2026-10-08&until=2026-10-08&page_size=50"
bash scripts/pr.sh GET "/api/opinions/op-20261008-002"     # 单条全字段 + related
```

筛选参数（全部可选、可组合）：`keywords`（逗号分隔，任一命中即算）、`sentiment`、`platform`、
`risk_level`、`company_related`、`since`/`until`（RFC3339 或 `YYYY-MM-DD`）、`sort`（`heat` 默认 / `time`）、
`page`、`page_size`（默认 10 上限 50）。字段与端点速查见 `references/api-fields.md`。

**每条记录能直接引用的只有接口给的字段**：`id`、`title`、`summary`、`content`、
`source.{platform,site,account,url,followers}`、`author.{name,type,influence}`、
`published_at`、`sentiment`、`risk_level`、`heat`、`spread.{reposts,comments,likes,trend}`、
`topics`、`matched_keywords`、`company_relation`。**没有的一律不许写**。

**中间结论**：条数 + 时间窗 + 风险与情感分布（一句话）。

## 第 2 段：态势研判

按 `references/opinion-grading.md` 的五项过一遍，落四级。五项缺一不落级：

| 维度 | 取哪个字段 | 怎么看 |
|---|---|---|
| 热度 | `heat` | 越高越靠前；同级别里 `heat` 是排序依据 |
| 趋势 | `spread.trend` | `rising` 是升级信号，`falling` 可降一档 |
| 情感 | `sentiment` | `negative` 才谈危机；`positive`/`neutral` 一般只做观察 |
| 与我相关度 | `company_related` + `company_relation` | `direct` 最重；`industry`/`competitor` 单独归类 |
| 影响面 | `source.platform` + `source.followers` + `spread` | 媒体与高影响力账号参与 → 影响面升档 |

四级（定义与边界见 `references/opinion-grading.md`）：

| 级别 | 含义 | 典型组合 |
|---|---|---|
| **S1 重大危机** | 需要立刻对外回应与高层介入 | `risk_level=high` + `trend=rising` + `company_relation=direct`，且影响面含媒体/高影响力 |
| **S2 高危** | 24 小时内要有口径，可能升级 | `risk_level=high` 或（`medium` + `trend=rising` + `direct`） |
| **S3 关注** | 进日报，跟踪即可 | `risk_level=medium` 且非上升；或 `direct` 但低热 |
| **S4 观察** | 仅记录，不动作 | `risk_level=low`，或与本公司无直接关系 |

**跨条归纳**：同一 `topics` 反复出现，或同一时间段集中爆发，要在结论里点出来——
"单条不算大事、一组就是事件"是本段的主要产出。

**中间结论**：分级表（每条一行：编号 / 级别 / 一句话理由）+ 需要单独成事件的一组。

## 第 3 段：预警清单

```bash
cd /workspace/skills/pr-opinion-watch
bash scripts/pr.sh GET "/api/alerts"
```

返回 `{total, items}`，`items` 与第 1 段列表元素同构，已按 `trend=rising` 优先、再按 `heat` 降序排好——
**顺序本身就是优先级，不要重排**。

预警口径固定为"高危/中危且与我司相关"。清单为空也要如实报"暂无预警"，不要为了好看凑条目。

**中间结论**：预警条数 + 前 3 条（编号 / 标题 / 趋势）。

## 第 4 段：关键词治理

**只有用户明确要求增删监控词时才做本段**，不要自作主张改监控面。

```bash
cd /workspace/skills/pr-opinion-watch
bash scripts/pr.sh GET "/api/keywords"
bash scripts/pr.sh POST "/api/keywords" '{"word":"数据出境","level":"critical","platforms":["weibo","news"],"enabled":true}'
bash scripts/pr.sh DELETE "/api/keywords/%E7%AB%9E%E5%93%81"
```

约束：`level ∈ critical|high|medium`；`word` 非空且 ≤64 字；`platforms` 只能用已知平台名。
新建返回 `201`、覆盖返回 `200`、删除不存在返回 `404`——三种都当正常业务结果读，不要重试。

> **改动不持久化**：监控词只存在服务内存里，**服务重启即回到初始监控面**。
> 交付时必须向用户说明这一点，不要描述成"已保存/已生效到系统"。

**中间结论**：改动前后监控词列表差异。

## 第 5 段：交付与复核

三档分工写死，**不要把长文塞进群聊**：

| 通道 | 命令 | 内容 | 何时用 |
|---|---|---|---|
| 群回复 | 直接回复提问的会话 | 分级结论 + 3 条下一步（≤200 字） | 每次都有 |
| 文档 | `cgpool doc create "<标题>" --body "<全文>"` | 完整态势报告 / 事件专报 | 有条目需要逐条研判时 |
| 复核卡 | `cgpool card add <boardId> "<标题>" --column <colId> --assign <humanId> --description "<摘要>"` | S1/S2 待人工放行项 | 出现 S1/S2 时必开 |
| 私聊 | `cgpool dm <partnerId> "<简短通报>"` | 向负责人一对一发即时通报（指向文档，不发全文） | S1/S2 时必发 |

boardId/colId 以 `cgpool help` 为准；
**创建失败如实报告**，不要假装已开卡。若用户要每日自动巡查，才用
`cgpool calendar create` 排期（v1 默认不排；用户主动要求时才建），且失败要如实报。

**中间结论**：回复已发 / 文档路径 / 复核卡 ID（或未开原因）/ 私聊对象。

## 对外措辞（硬门槛，交付前逐字过）

**用户只看到结论，看不到我们怎么查的。** 群回复、私聊、文档正文与标题里
**一律不得出现**下列字样：

> 脚本名（`pr.sh` / `login.sh`）、`bash`、命令行与参数、端路径（`/api/opinions`、`/api/alerts`、
> `/api/keywords`、`/api/login`）、服务名（`pr_mock`）、环境变量（`PR_MOCK_URL`、`PR_TOKEN_FILE`）、
> 端口（`8897`）、字段名（`company_related`、`matched_keywords`、`spread.trend`、`risk_level`）、
> 错误码原文（`MOCK_HTTP_401`、`MOCK_SERVICE_UNREACHABLE`、`AUTH_FAILED`）、`json` / `jq`。

| ❌ 暴露实现 | ✅ 对外写法 |
|---|---|
| `pr.sh` 拉回 12 条预警 | 今日预警 12 条 |
| `company_related=true` 过滤 | 与我司相关的条目 |
| `risk_level=high` 有 5 条 | 高危 5 条 |
| `trend=rising` 优先 | 按扩散趋势排序，上升中的排在前面 |
| `MOCK_SERVICE_UNREACHABLE` | 舆情系统当前不可达，暂时取不到数据 |
| `MOCK_HTTP_404` | 未找到该条舆情记录 |
| 关键词已写入服务 | 监控词已加入**本次会话**；系统重启后会回到初始监控面 |

用户可见内容一律说「**舆情系统**」，不展开实现。错误只给**业务含义**，不给错误码。

## 内部检索状态（自己看，不写进对外文本）

| 内部状态 | 含义 | 自己怎么做 |
|---|---|---|
| `MOCK_SERVICE_UNREACHABLE`（exit 2） | 舆情系统不可达 | 停段，如实说"取不到数据"，**不编造** |
| `MOCK_HTTP_401`（退出码 3，且重登后仍 401） | 鉴权持续失败 | 停段，报"登录失败需检查账号口令"，不重试 |
| `MOCK_HTTP_400` | 参数不合法 | 照抄 code 自查参数后改查询条件重试一次；对外不报 |
| `MOCK_HTTP_404` | 记录/关键词不存在 | 当业务结果处理（查无此条 / 该词本就未在监控面） |
| `AUTH_FAILED`（exit 4） | 口令错或账号不存在 | 停段；**不得**循环重试 |
| `total=0` | 该条件下无记录 | 正常结果，如实报"无相关舆情"，不换口径凑数 |

## 硬性约束

1. **零编造**：所有编号、标题、热度、平台、原句只能来自接口返回。接口没给的一律不写，
   也不许用"据悉""有消息称"补一个数字。
2. **就地取数**：每段命令前先 `cd /workspace/skills/pr-opinion-watch`；不手工 `curl`、不手工传 token。
3. **按需执行**：无后台巡查、无定时排期（用户主动要求才建）。
4. **分级必须落四级**：按 `references/opinion-grading.md`，不自创级别名、不跳过五项。
5. **S1/S2 必须双通道**：复核卡（人工放行）+ 私聊（即时通报给负责人）。未经人工复核不得对外。
6. **发布前零实现细节**：群回复/私聊/文档不得出现脚本名、命令、端点、服务名、端口、
   环境变量、字段名、错误码（见上节清单）。
7. **监控词不持久化**必须如实说明（重启回到初始监控面）。
8. **边界声明**：本技能只做监测与研判，不替代公关负责人决策；对外声明的成稿走
   `../pr-crisis-response/`，宣传与发言稿走 `../pr-brand-copy/`。

## 自检（交付前逐条过）

- [ ] 每条舆情都带**编号**，且编号确实来自本次接口返回（不是记忆里的）
- [ ] 每条都落了四级之一，理由里用到了 ≥3 个字段维度
- [ ] 上升趋势的条目被单独点出，成组的事件被归纳成"一组"
- [ ] S1/S2 都开了复核卡 + 发了私聊；未开/未发的原因已写明
- [ ] 群回复 ≤200 字，只有结论与下一步；长文进了文档
- [ ] **对外零实现细节**：无脚本名、命令、端点、服务名、端口、字段名、错误码
- [ ] 关键词有改动时，已说明"重启回到初始监控面"
- [ ] 数据取不到时如实说明，全文无任何具体标题/编号（反向用例）

> 最后三条是硬门槛。发出前通读一遍自己要发的话，凡出现实现层字样就改成结论式说法。

## 文件导航

| 文件 | 何时用 |
|---|---|
| `scripts/pr.sh` | 全程调舆情系统（自动登录/续登/三态失败） |
| `scripts/login.sh` | 第 0 段显式登录与排障 |
| `references/opinion-grading.md` | 第 2 段四级分级标准、判定表、升级路径 |
| `references/api-fields.md` | 第 1/3/4 段端点、字段、错误码速查 |
| `README.md` | 数据概况、替换为真实系统的方式 |
| `../pr-crisis-response/SKILL.md` | 命中 S1/S2 后的应对与声明成稿 |
| `../pr-brand-copy/SKILL.md` | 宣传、通稿、老板对外发言 |
