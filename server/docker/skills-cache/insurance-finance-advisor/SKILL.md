---
name: insurance-finance-advisor
description: 中国家庭财务体检+保险分析+产品推荐（数据来自 Finance/Insurance Mock 服务）。
  当用户提供身份证号、客户ID，或提出客户画像、财务体检、五险一金、个税、保障缺口、产品推荐、
  产品对比、利益测算、长期经营计划、跟进计划类请求时使用。所有金额/费率/IRR 一律来自 API
  或 scripts/ 计算，禁止凭记忆编造。
license: MIT（references/01-04、scripts/*.py、assets/ 继承自 MIT 的 personal-finance-insurance-cn）
---

# 保险金融顾问（Mock 数据通路版）

面向家庭客户的一体化分析技能：财务体检 → 保障缺口 → 产品对比推荐 → 利益测算 → 长期经营计划与跟进。
数据一律来自两个 Mock 服务（`finance_mock` :8891 / `insurance_mock` :8892）与本地脚本。

> **服务真断网时（仅 `MOCK_SERVICE_UNREACHABLE`）明确报错停段，`MOCK_HTTP_*` 是参数错、照 body 纠正重试；任何情况绝不编造金额。**
> 所有产品均为「示例-」虚构条目，响应自带 disclaimer：模拟数据，非真实产品，不构成投保建议。

## 工作流总览（6 段，严格按序，每段给中间结论）
第 3 段   产品对比与推荐    → insure.sh 检索 + compare → 九维对比表
第 3.5 段 利益测算          → 储蓄类 illustration（现金价值 + IRR）
第 3.7 段 沟通复盘与下一步   → crm_mock 记录挖掘：出入清单、未入档线索、下一步沟通建议
第 4 段   长期经营计划与跟进 → 方案 + 12 个月节奏 + 触发器 + cgpool 日历/卡片
第 5 段   合规复核与内容产出 → compliance_check.py 扫描全部对外文本；文字内容稿；人工复核流转
```

每段结束给用户**明确的中间结论**再继续；禁止一次性倾倒全部内容。

**能力与五类助手映射**：
| 助手能力 | 对应段落 |
|---|---|
| 客户经营（画像/需求诊断） | 第 0 段（画像卡）+ 第 1/2/2.5/3.7 段 |
| 产品顾问（推荐/对比/测算/知识库） | 第 3/3.5 段 + `/kb` 知识库 |
| 客户规划（方案/节奏/跟进） | 第 4 段 |
| 合规审核（话术/来源/人工复核） | 第 5 段 5.1/5.3 |
| 内容营销（文字稿） | 第 5 段 5.2 |

> 身份证号是首选检索键（`/lookup?id_card=`），但**名字也能直接查**：`/lookup?name=<姓名>`
> （成员名全局唯一，返回里自带 `id_card` 回填，后续链路照常用身份证号）。
> **禁止做真实性/校验位验证**（mock 号码不满足 GB 校验位是预期）。查到档案即视为有效客户。

---

## 第 0 段：数据获取（替代「先问再算」——mock 就是数据源）

```bash
bash scripts/fetch.sh "/lookup?id_card=<身份证号>"   # 首选
bash scripts/fetch.sh "/lookup?name=<姓名>"          # 无身份证号时用名字，返回含 id_card
# → {"data":{"household_id":"H-009","member_name":"赵和平","id_card":"370203198503104231",...}}
bash scripts/fetch.sh "/households/<id>"          # 完整档案
bash scripts/fetch.sh "/households/<id>/gap"      # 保障缺口（唯一数值来源）
bash scripts/fetch.sh "/households/<id>/projections?rate=2.5"  # 目标测算
bash scripts/fetch.sh "/households/<id>/assessment"  # 风险项+信息缺口（机械产出，第 2.5 段输入）
bash scripts/crm.sh "/interactions?id_card=<身份证号>"   # 该客户历史沟通记录
bash scripts/crm.sh "/interactions?member=<姓名>"        # 无身份证号时用名字子串
bash scripts/crm.sh "/interactions?household_id=<id>&q=<关键字>"  # 按人+关键字检索
bash scripts/crm.sh "/customers/<id>/timeline"           # 沟通时间线+未闭环跟进
```

脚本失败三态（不要混淆）：

| 输出 | 含义 | 对策 |
|---|---|---|
| `MOCK_SERVICE_UNREACHABLE`（exit 2） | 真断网：服务没起/端口不通 | 停段，明确告知服务不可达，不编造 |
| `MOCK_HTTP_400: …`（exit 3） | 参数错（如缺 id_card/name、rate 非法） | 照 body 纠正参数重试，不算服务挂 |

- `MOCK_HTTP_404: …`（exit 3）→ 换检索键（id_card ↔ name ↔ 户 ID）或列待确认清单；只有 `MOCK_SERVICE_UNREACHABLE`（exit 2）才停段。
- 档案中缺失的字段列入「待确认清单」（继承 CN 原则：缺失项标注为假设，不静默编造）。


## 第 1 段：财务体检

读 `references/01-financial-health-check.md`，跑 `python3 scripts/financial_health.py`。
参数从 mock 数据映射（单位：元）：

| 脚本参数 | 映射 |
|---|---|
| `--emergency-months` | 流动资产 / 月支出（流动资产 = /gap 的 `inputs.liquid_assets`） |
| `--saving-rate` | (月收入 − 月支出) / 月收入，用 `monthly_income_total` 与 `monthly_expenses` 合计 |
| `--debt-ratio` | 月负债还款（Σ liabilities.monthly_payment）/ 月收入 |
| `--mortgage-to-networth` | 房贷余额 / (流动资产 + 房产估值 − 总负债)；房产估值未知时列入假设 |
| `--coverage-multiple` | Σ寿险保额 / 家庭年收入（税前 Σ annual_income） |
| `--premium-ratio` | Σ policies.annual_premium / 家庭年收入 |
| `--allocation-match` | 权益占比（股票+股票型基金）/流动资产 vs (100 − 户主年龄)% 规则，匹配≈1.0、偏离按比例 |
| `--income-stability` | `income_stability`：体制内 1.0 / 企业 0.5 / 自由职业 0.3 |

再对**每位有收入成员**跑五险一金与个税（城市必须用成员 `residence.city`）：

```bash
python3 scripts/social_insurance_tax.py --city <成员residence.city> \
  --salary <annual_income/12> --bonus <年终奖分摊> \
  --children <tax.children> [--elderly-only-child] [--rent|--mortgage]
```

- 天津命中 `assets/cities.json` 已核实参数；**其他城市（成都/长沙/杭州/北京/西安/上海/宁波）未收录**，
  脚本走保守默认并输出「⚠️ 待核对」——这是预期行为，报告必须保留该标注。
- 禁止把天津参数套到其他城市。

**中间结论**：体检总分与评级 + 每位成员税后/社保/公积金/个税关键数。

## 第 1.5 段：客户画像卡（客户经营助手的核心产出）

第 0-2 段完成后，先产出**一页式画像卡**（模板见 `references/report-template.md` 顶部），
后续所有段落与对话都基于这张卡：家庭结构 / 收入支出 / 资产负债 / 保障现状 / 三大缺口 /
风险项 Top3 / CRM 关键线索 Top3 / 当前阶段与主目标。新信息（出入核实、新线索）落地后**同步更新画像卡**。

## 第 2 段：保障缺口

数值**唯一来源**是 `finance_mock /gap`（`life_gap / critical_illness_gap / accident_gap / medical_status`）。
读 `references/02-insurance-gap-sizing.md` 的风险四象限与险种口径做**解读与优先级排序**（不重算数字）。
`python3 scripts/insurance_gap.py` 仅作可选交叉复核；与 /gap 不一致时**以 /gap 为准**并注明口径差异。

- `underwriting_flags` 命中的成员：按 `references/suitability-rules.md` 标注核保风险（除外/加费/延期）。
- `medical_status.has_major_medical == false` 的成人 → 百万医疗为第一优先补齐项。

**中间结论**：三类缺口数字（引自 /gap）+ 配置优先级排序。

## 第 2.5 段：风险项与信息缺口逐一解读

对 `/assessment` 的 `risk_items[]`（severity high→medium→low 排序，**逐条不得遗漏**）：

1. **引用 evidence**（服务端给出的原始字段与数值，禁止改写数字）
2. **解读**：该风险为何成立，结合 CN `references/01/02` 口径（收入替代年限、负债刚性、流动性缓冲、风险四象限）
3. **建议**：给出具体可执行动作（险种方向/核保动作/预算调整），与 `advice_hint` 对齐并可细化

对 `data_gaps[]`：逐条列入「待确认清单」——`field` + `why_needed` + `how_to_collect`，
并在报告四件套的「数据缺口」中体现；涉及测算假设的（如房产市值）标注当前采用的假设值。

**中间结论**：按严重度排序的风险清单 + 需向客户补充收集的信息清单。


## 第 3 段：产品对比与推荐

```bash
bash scripts/insure.sh "/products?query=<类别关键词>&page_size=10"   # 检索
bash scripts/insure.sh "/products/compare?ids=<id1>,<id2>,<id3>"     # 对比（≤5个）
bash scripts/insure.sh "/kb?product_id=<id>"          # 该产品条款/核保/理赔知识条目
bash scripts/insure.sh "/kb?q=<关键字>"               # 知识库关键字检索
```

按 CN `references/03-policy-comparison.md` 的**固定九维**建对比表：
保险责任/赔付触发、责任免除、等待期/犹豫期/宽限期、保额与赔付、免赔额与社保目录、续保条件、健康告知与核保、保费与缴费期、理赔流程。
九维信息来自 compare 返回的字段（exclusions、waiting_period_days、health_notice、coverage_period、payment_years、annual_premium…）；
CN 条款红线逐条过 mock 的 `exclusions` 等字段，命中即高亮警告。

筛选硬规则见 `references/suitability-rules.md`（年龄越界剔除、核保命中标注、预算上限、单发行方 ≤2 候选、红线降级）。

**推荐理由卡（每个入选产品必附，无理由不推荐）**，逐条引用可核数据：
1. **命中缺口**：`/gap` 的具体缺口数字 + `recommends_for.gap_type` 对应关系
2. **九维要点**：续保/免责/等待期等关键结论（引用产品字段，如 coverage_period、exclusions）
3. **核保结论**：客户 `health_flags`/`occupation_class` 命中该产品 `underwriting_rules` 的条目 → 结论与 note 原文；无命中 → 标「标准体可投」
4. **预算适配**：compare 返回的 `premium_table` 示例保费 vs 预算上限（月结余×12×20%）
5. **红线检查**：suitability-rules 第 5 条逐条核对结果
6. **知识库论据**：条款/核保/理赔论据引用 `/kb` 条目 **ID**（如 KB-011 甲状腺总则），禁止凭记忆编造条款细节

**中间结论**：九维对比表 + 带理由卡的推荐清单 + 明确下一步动作。

## 第 3.5 段：利益测算

对入选的**储蓄类**产品（增额终身寿/年金）：

```bash
bash scripts/insure.sh "/products/<id>/illustration?age=<户主年龄>&annual_premium=<额>&payment_years=10"
```

- 参数规则：`age` = 户主年龄；`annual_premium` ≤ 家庭月结余 × 12 × 20%（月结余 = monthly_income_total − 月支出合计）；`payment_years` = 10
- 报告引用 `cash_values`、`total_paid`、`irr`（并注明 `assumptions` 口径）。

**中间结论**：现金价值演进要点 + IRR 与保证利率的关系。

## 第 3.7 段：沟通记录线索挖掘与下一步沟通建议

先拉全量沟通数据，再挖三层：

**① 记录概览**（引用 `/customers/<id>/timeline`）：沟通次数、渠道分布、首次/最近沟通、未闭环跟进（open_follow_ups）。

**② 信息出入清单**：逐条对比 CRM 记录 vs 当前档案（finance_mock），同一字段两处口径不同的全部列出：
记录出处（ID/时间）、客户当时口径、当前档案值、可能解释（信息过时/口径差异/新变化/隐瞒）、处置（列入待确认清单/影响哪些测算）。示例：记录称配偶兼职月入 2-3 万而档案记 0；记录称无赡养支出而档案记月 3000。

**③ 未入档线索**：记录中提到但档案完全没有的信息——新增收入（租金/兼职/海外项目）、隐藏资产（房产/债权）、
隐藏负债或未来负债（借款/扩产贷款）、健康事件（支架/新体检异常）、家庭事件（怀孕/换城市/股权变动）。
每条标注：出处、对保障/财务的影响方向、建议核实的动作。

**④ 下一步沟通建议**（对顾问的直接弹药）：
- 沟通目标（一个主目标+至多两个次目标，承接未闭环跟进与最近一次承诺）
- 切入点：用出入/线索设计开场（如"上次说看苏州的机会，定了没"）
- 需确认问题清单：本次沟通要关闭哪些信息缺口（对应 data_gaps 与出入项）
- 话术要点：给 2-3 句可直接说的话（顾问口吻）；客户可能反应与接法
- 渠道与时机：结合渠道偏好与 follow_up.promised_at 给建议

## 第 4 段：长期经营计划与跟进

产出：

1. **家庭保障方案**（成员 × 险种 × 保额 × 优先级，对应第 2 段缺口与第 3 段产品）
2. **产品配置节奏**（先保障后储蓄、先大人后小孩、核保前置的投保顺序与预算分配；给出 12 个月执行表）
   - **触发器**：结婚/离婚、生育、购房换房、换工作或离职、收入变动>20%、体检异常、保单周年、医疗险续保到期前 30 天——任一触发即重跑缺口分析
3. **跟进节点**，并落地为协作工具待办：

```bash
# 年度复盘（例：次年保障年度检视）
cgpool calendar create "<家庭名>保障方案年度检视" --at <ISO时间> \
  --kind agent_task --assignee <humanId> --prompt "复盘 H-001 保障缺口与产品配置，重跑 /gap 对比"
# 半年度节点
cgpool calendar create "<家庭名>保单周年与缴费提醒" --at <ISO时间> \
  --kind agent_task --assignee <humanId> --prompt "核对保单缴费与续保条件变化"
# 看板跟进卡
cgpool card add <boardId> "<家庭名>保障配置跟进" --column <colId> --assign <humanId> \
  --description "六节报告要点与下一步动作"
```

（确切参数以 `cgpool help` 为准；创建失败如实报告，不得谎称已建。）

**中间结论**：方案摘要 + 已创建的日历/卡片 ID。

## 第 5 段：合规复核与内容产出

### 5.1 合规检查（所有对外文本，发送前强制）

报告、话术、文案——凡可能发给客户/对外的文本，落盘后必须运行：

```bash
python3 scripts/compliance_check.py <落盘文件>
```

- exit 1（存在高风险/中风险）：逐条修复（改写表述/补来源标注）→ 重跑至 exit 0
- 关键数字必须带来源标注（`（来源：/gap）`、`（来源：financial_health.py）` 等）
- 违规词库为演示口径；发现词库未覆盖的可疑表述同样要改写并在交付说明中标注

### 5.2 内容营销文字稿（口播/海报/短视频不在本技能范围）

按 `references/content-templates.md` 五类模板生成：朋友圈科普 / 节日关怀 / 年度保障总结卡 /
险种科普短文 / 理赔服务提醒。生成时绑定当前客户画像卡做个性化，产出后走 5.1 合规检查。

### 5.3 人工复核流转（发送前硬门槛）

合规检查通过 ≠ 可以直接发送：

```bash
cgpool card add <boardId> "【待复核】<内容标题> → <目标客户/渠道>" --column <colId> \
  --assign <humanId> --description "合规检查已过（exit 0）；请人工复核后放行"
```

- 文件头标注：`> 复核状态：待人工复核`；未经复核的内容不得标记为"已发送"
- 顾问驳回 → 修改 → 重跑 5.1 → 重新提卡

**中间结论**：合规检查结果（命中数）+ 待复核卡片 ID。

## 输出规范（六节报告）

用 `references/report-template.md` 生成 Markdown 报告落盘。每次输出必须包含四件套：
**关键假设 / 数据缺口 / 风险提示 / 免责声明**（含「示例-」虚构产品声明）。

## Non-negotiables（硬性约束）

- **城市口径严禁跨市套用**：社保/公积金按成员 `residence.city` 从 `assets/cities.json` 取参；未收录城市保留「⚠️ 待核对」。
- **计算必须跑 scripts/API**：个税、五险一金、保额、现值、IRR 一律执行脚本或服务端接口，禁止心算口算。
- **服务或脚本不可达 → 明确报错不编造**：`MOCK_SERVICE_UNREACHABLE`（真断网）或脚本报错时停止该段；`MOCK_HTTP_*` 按第 0 段三态表纠正重试，不算服务挂。
- **Mock 语义**：所有产品均为「示例-」虚构并带 disclaimer；家庭数据与沟通记录均为虚构演示数据。
- **CRM 出入仅作线索**：沟通记录与档案的出入必须列成「待确认清单」让顾问核实，禁止直接当结论改写档案数字。
- **隐私**：demo 数据虚构；真实接入时先脱敏（姓名/身份证号/保单号/银行账号），不写日志、不上传外部服务。
- **四件套**：输出必含关键假设、数据缺口、风险提示、免责声明。
- **合规硬门槛**：对外文本发送前必须过 compliance_check.py 并经人工复核；数据来源标注缺失视为不合规；禁止教唆隐瞒告知、承诺收益/赔付、炒停售。
- **边界声明**：不替代 CPA（税务）、持牌保险顾问（投保）、律师（遗产与合同）。

## 文件导航

| 文件 | 何时用 |
|---|---|
| `scripts/fetch.sh` / `scripts/insure.sh` / `scripts/crm.sh` | 第 0/3/3.7 段调 mock API |
| `scripts/financial_health.py` | 第 1 段体检打分（CN 原件） |
| `scripts/social_insurance_tax.py` | 第 1 段五险一金+个税（CN 原件） |
| `scripts/insurance_gap.py` | 第 2 段可选交叉复核（CN 原件） |
| `scripts/compliance_check.py` | 第 5 段对外文本合规扫描 |
| `references/content-templates.md` | 第 5.2 段内容营销文字模板 |
| `references/field-dictionary.md` | mock 字段中文名/公式/参数映射 |
| `references/suitability-rules.md` | 第 2/3 段核保与筛选硬规则 |
| `references/report-template.md` | 第 4 段后生成六节报告 |
| `references/01..04`（CN） | 体检/缺口/对比/社保校准口径 |
| `assets/cities.json`、`assets/report_template.md`（CN） | 城市参数与报告基底 |
