# 项目周报模板（六节 + 四件套）

文件头：`> 复核状态：待人工复核（外发版必须）` + `> 数据说明：示例-虚构演示数据`

## 1. 总体态势
项目总数 / 风险项目数 / high 风险 Top3（引规则 ID）+ 一句话结论（来源：`/projects`、各 `/assessment`）。

## 2. 项目风险明细
逐项目表：project_id / 风险项 ID / severity / evidence 原文 / 建议动作。
evidence（due、progress_pct、days_overdue、active/capacity）原样引用，禁止改写数字。

## 3. 调度动作（含 PM 决策位）
每个风险项目：`/linguists` Top3 候选理由卡 + **PM 决策位（空栏待签）**。
超载译员调出建议单列，标注「待 PM 与当事人确认」。

## 4. 审校积压与质量
R-REVIEW-BACKLOG 命中项目的 pending 审校清单（数量、语对、due），建议排序。

## 5. 下周计划
里程碑到期表（7 天内）+ 动作 owner + 干预点（due 前 3 天提醒已建/待建）。

## 6. 待确认清单
data_gaps（D-DUE 补排期）+ 调度决策位 + 客户改期谈判项。

## 四件套

```markdown
## 关键假设
- <评估基准日（assessment.assumptions.now）；负载口径=active/capacity>

## 数据缺口
- <D-DUE 等逐条 or "无">

## 风险提示
- <high 风险汇总；超载译员名单>

## 免责声明
- 本周报基于「示例-」虚构演示数据（mock 服务），进度与负载以项目系统实际数据为准。
```
