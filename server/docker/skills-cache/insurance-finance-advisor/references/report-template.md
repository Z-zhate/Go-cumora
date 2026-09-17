# 六节报告模板（insurance-finance-advisor）

以 CN `assets/report_template.md` 为基底扩展。每节首行必须标注数据来源端点/脚本。
生成后落盘到工作目录（如 `reports/<household_id>-<日期>.md`）。

---

# 客户画像一页卡（第 1.5 段产出，随分析滚动更新）

| 维度 | 内容 |
|---|---|
| 家庭结构 | <成员/年龄/职业/角色，单收入标注 ⚠️> |
| 收入与结余 | 月收入 X / 月支出 Y / 月结余 Z（口径：税后） |
| 资产与负债 | 流动资产 X / 期限类贷款 Y（来源：/gap inputs） |
| 保障现状 | 已有保单一览（险种/保额/状态） |
| 三大缺口 | 寿险 X / 重疾 Y / 意外 Z（来源：/gap） |
| 风险项 Top3 | （来源：/assessment，按严重度） |
| CRM 关键线索 Top3 | （来源：crm_mock，含出处记录 ID） |
| 当前阶段与主目标 | <如：家庭成长期 → 补齐寿险缺口> |

---

# 客户家庭财务与保障分析报告：<family_name>（<household_id>）

> 数据来源：`finance_mock GET /households/<id>`；生成时间：<ISO 时间>；
> 声明：全部为虚构演示数据（mock:fixtures/households.json#<id>）。

## 一、财务体检与客户画像

<!-- 来源：python3 scripts/financial_health.py + python3 scripts/social_insurance_tax.py（逐成员） -->

- 家庭画像：城市、家庭阶段、收入稳定性、成员构成（姓名/年龄/职业/职业类别/社保类型）
- 体检八项指标表（实测值/健康值/评级/得分）与总分评级
- 五险一金与个税表（逐成员）：社保基数、个人缴付、公积金、专项附加扣除、年度应纳税与税后
- 城市参数状态：天津=已核实；其他城市=保守默认 ⚠️ 待核对（保留标注与核验路径）


## 二、保障缺口诊断

<!-- 来源：finance_mock GET /households/<id>/gap（唯一数值来源） -->

- `life_gap` / `critical_illness_gap` / `accident_gap`（精确引用 API 数字）
- `medical_status`：成人百万医疗覆盖情况
- `underwriting_flags`：命中成员与健康/职业核保提示（结合 references/suitability-rules.md）
- 风险四象限解读与配置优先级（CN references/02 口径，只解读不重算）

### 2.5 风险项与信息缺口（来源：`GET /households/<id>/assessment`）

| # | 严重度 | 风险项 | 证据（evidence 原文） | 解读 | 建议 |
|---|---|---|---|---|---|
| 1 | high | <category/id> | <字段与数值> | <结合 CN 01/02 口径解读> | <可执行动作> |

（逐条覆盖 risk_items[]，不得遗漏；其后列 data_gaps[] 待确认清单：field / why_needed / how_to_collect / 当前采用的假设值）

## 三、产品推荐与九维对比表

<!-- 来源：insurance_mock GET /products?query=…、GET /products/compare?ids=… -->

- 候选产品（id/名称/类别/发行方，全部「示例-」虚构）
- 九维对比表：保险责任/赔付触发、责任免除、等待期、保额与赔付、免赔额与社保目录、续保条件、健康告知与核保、保费与缴费期、理赔
- 条款红线逐条核对结果（命中即高亮警告）
- 筛选硬规则执行记录（年龄剔除/单发行方 ≤2/预算上限）
- **推荐理由卡（每产品必附，无理由不推荐）**：
  - 命中缺口：<gap 数字>（/gap）↔ recommends_for.gap_type=<type>
  - 九维要点：<续保/免责/等待期结论，引用产品字段>
  - 核保结论：<underwriting_rules 命中条目原文>（无命中 → 标准体可投）
  - 预算适配：premium_table 示例保费 <值> vs 上限 <月结余×12×20%>
  - 红线检查：<suitability-rules 第 5 条结果>

## 四、利益测算（现金价值 + IRR）

<!-- 来源：insurance_mock GET /products/<id>/illustration?age=…&annual_premium=…&payment_years=10 -->

- 测算参数与预算约束（年缴 ≤ 月结余×12×20%）
- 关键年度现金价值（第 10/20/30 年）与 `total_paid`
- `irr` 与 `guaranteed_rate` 关系说明（引用响应 assumptions 口径）

## 五、长期经营计划

- 家庭保障方案表：成员 × 险种 × 建议保额（对应缺口）× 优先级 × 预算
- 配置节奏：投保顺序、核保前置动作（体检/智能核保）、年度加保路径
- **12 个月执行表**：| 月份 | 动作 | 对应缺口/产品 | 预算 |
  （示例：M1 张伟定寿投保；M2 李娜核保预审；M3 全家意外；M6 年中检视…）
- **触发器**（任一发生 → 重跑缺口分析）：结婚/离婚、生育、购房换房、换工作或离职、
  收入变动>20%、体检异常、保单周年、医疗险续保到期前 30 天
- 与家庭目标（education/retirement/housing/medical/legacy）的衔接

### 5.3 沟通记录复盘与下一步沟通建议

<!-- 来源：crm_mock GET /interactions?id_card=…、/customers/<id>/timeline -->

- 沟通概览：次数/渠道/首次与最近沟通/未闭环跟进（open_follow_ups）
- 信息出入清单：记录出处 / 客户口径 / 当前档案值 / 可能解释 / 处置（待确认）
- 未入档线索：新收入、隐藏资产负债、健康事件、家庭事件（逐条：出处+影响方向+核实动作）
- **下一步沟通建议**：目标 / 切入点 / 需确认问题清单 / 话术要点（2-3 句可直说）/ 渠道与时机

## 六、跟进节点清单

<!-- 来源：cgpool calendar create / card add 执行结果 -->

| 时间 | 事项 | 工具对象 | 状态 |
|---|---|---|---|
| <ISO> | 年度保障检视 | 日历事件 <id> | 已创建 |
| <ISO> | 保单周年提醒 | 日历事件 <id> | 已创建 |
| — | 配置跟进卡 | 看板卡 <id> | 已创建 |

---

## 四件套（必填）

- **关键假设**：房产估值、退休年龄、通胀/贴现率、年终奖分摊方式等
- **数据缺口**：mock 未覆盖或缺失字段（逐项列出）
- **风险提示**：核保风险、收入波动、利率假设敏感性
- **免责声明**：模拟数据，非真实产品，不构成投资/税务/保险建议；最终投保须经持牌顾问与条款原文确认
