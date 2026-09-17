# 推荐筛选硬规则（suitability rules）

按顺序执行；任何一步命中「剔除/降级」都要在报告的「筛选硬规则执行记录」中留痕。

## 1. 年龄越界剔除

候选产品的 `min_age ≤ 被保险人年龄 ≤ max_age`，越界直接剔除（不进对比表）。

## 2. 核保风险标注

`finance_mock /gap → underwriting_flags` 命中的成员（health_flags 非空或 occupation_class ≥ 3）：

- 候选产品 `health_notice: true` → 该产品对该成员**标注核保风险**，结论按以下分级：
  - health_flags 与产品保障责任直接相关（如甲状腺结节 vs 重疾/医疗）→ 标「**除外/加费**风险，需智能核保或人工核保」
  - occupation_class ≥ 3 → 标「职业类别核保」，意外险/寿险费率或拒保风险
  - 资料不足或情形严重 → 标「**延期**：待复查/资料齐全后再投」
- `health_notice: false`（如意外险）→ 不受健康告知影响，但职业类别规则仍适用。
- 命中成员的已持保单若含「除外责任待确认」类 notes → 在缺口诊断中提示复核。

## 3. 预算上限

家庭年缴总保费（新方案 + 已有保单 annual_premium）≤ 家庭月结余 × 12 × 20%。

- 月结余 = `monthly_income_total` − Σ`monthly_expenses`
- 超限 → 先砍储蓄类（年金/增额终身寿）额度，**不得砍保障类保额**；仍超 → 明示「预算不足，优先保额、拉长期限、选定期」。

## 4. 单发行方 ≤ 2 个候选

同一 `insurer` 进入最终推荐 ≤ 2 个产品；超出按九维得分与费率留优。

## 5. CN 条款红线（命中 → 降级或排除）

依据 references/03-policy-comparison.md，逐条核对 mock 字段：

| 红线 | mock 字段证据 | 处置 |
|---|---|---|
| 医疗险不保外购药/特药 | description、tags 无外购药/特药责任 | 降级（排序靠后并注明） |
| 医疗险无保证续保 | coverage_period 不含「保证续保」 | 降级；续保需重新核保 → 警示 |
| 重疾不含高发轻中症 | description/tags 无轻中症 | 降级 |
| 寿险免责异常宽泛 | exclusions 条目数明显多于同类 | 警示并说明 |
| 捆绑/返还型混合 | tags 含「返还」「分红」类字样 | 排除（除非用户点名），建议 IRR 拆算 |
| 储蓄类 IRR 显著低于 guaranteed_rate | illustration irr < g − 0.005 | 异常信号：重算或排除 |

## 6. 推荐顺序原则（CN 口径）

先保障后储蓄、先大人后小孩、先第一经济支柱后第二支柱；
百万医疗全员补齐 → 重疾/寿险按缺口排序 → 意外险兜底 → 储蓄类用剩余预算。


## 7. 推荐理由强制引用（无理由不推荐）

每个入选产品的「推荐理由卡」必须逐条引用**可核数据**，禁止无出处形容词：

- 命中缺口：引用 `/gap` 具体数字 + 产品 `recommends_for.gap_type` 对应关系
- 核保结论：客户 `health_flags`/`occupation_class` 命中产品 `underwriting_rules` 时，**原文引用** conclusion 与 note；无命中标「标准体可投」
- 预算适配：compare 响应 `premium_table` 示例保费 vs 预算上限
- 解读与建议口径：CN references/01、02；风险项证据来自 `/assessment` 的 `risk_items[].evidence`，禁止改写数字