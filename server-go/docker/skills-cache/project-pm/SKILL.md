---
name: project-pm
description: 新译科技翻译项目 PM 助手（mock 数据通路版）。当用户提出项目巡检、里程碑风险、
  译员排期/调度、项目周报、审校积压类请求时使用。所有进度/字数/评级一律来自 API，
  禁止凭记忆编造；调度仅给候选与理由，PM 人工定人。
---

# 项目 PM 助手（NewTranx Mock 数据通路版）

面向翻译项目经理的巡检与周报技能：项目概览 → 逐项目风险解读 → 调度建议 → 周报落盘 → 卡片/日历。
数据来自 `project_mock`（:8896）；调度建议必须经 PM 人工确认。

> **服务不可达时明确报错（输出 MOCK_SERVICE_UNREACHABLE 的上下文），绝不编造进度与评级。**
> 全部项目与译员均为虚构演示数据（译员名「示例-」前缀），响应自带 disclaimer。

## 工作流总览（5 段，严格按序，每段给中间结论）

```
第 0 段   项目概览    → pm.sh /projects → 全量清单
第 1 段   风险解读    → /projects/{id}/assessment 逐条（evidence 不改写）
第 2 段   调度建议    → /linguists Top3 理由卡 → PM 人工定
第 3 段   周报落盘    → 六节+四件套（外发客户须过 compliance_check）
第 4 段   卡片/日历   → due 前 3 天提醒 cgpool calendar create
```

## 第 0 段：项目概览

```bash
bash scripts/pm.sh "/projects"
```

输出全量项目清单表（project_id / 客户 / 名称 / 语对 / 字数 / 质量档 / 里程碑数），
标记需优先巡检的候选（字数大、里程碑多的在前）。

**中间结论**：项目清单 + 本轮巡检顺序。

## 第 1 段：风险解读

```bash
bash scripts/pm.sh "/projects/XM20260114/assessment"
```

对 `risk_items[]`（severity high→medium→low，**逐条不得遗漏**）：

1. **引用 evidence**（due/progress_pct/days_overdue/active_words/capacity_words，禁止改写）
2. **解读**：规则含义（R-DELAY 逾期 / R-RISK 7 天内滞后 / R-OVERLOAD 译员超载 / R-REVIEW-BACKLOG 审校积压）
3. **建议动作**：与 advice_hint 对齐（加人/调档/跟客户改期），具体到资源

`data_gaps[]`（D-DUE）：列入「待 PM 确认清单」——补排期后回填。

**中间结论**：按严重度排序的风险清单 + 待确认排期缺口。

## 第 2 段：调度建议

```bash
bash scripts/pm.sh "/linguists?pair=zh-en&domain=专利&words=30000"
```

Top3 候选理由卡（评级 / 余量 / 领域命中——全部来自 reasons 字段）。
**仅给候选与理由，PM 人工定人**；技能不得输出「已指派」。
超载译员（R-OVERLOAD 命中者）不会出现在候选里——把调出建议写给 PM 确认。

**中间结论**：每个风险项目的候选表 + 待 PM 决策清单。

## 第 3 段：周报落盘

按 `references/weekly-template.md` 生成六节 Markdown 落盘：
总体态势 / 项目风险明细 / 调度动作（含 PM 决策位）/ 审校积压与质量 / 下周计划 / 待确认清单。
四件套必含：关键假设 / 数据缺口 / 风险提示 / 免责声明。

**外发客户的版本必须先过合规**（内部版跳过）：

```bash
python3 scripts/compliance_check.py <落盘文件>   # exit 0 才可外发 + 人工复核卡
```

**中间结论**：周报路径 + （如外发）合规命中数与复核卡 ID。

## 第 4 段：卡片/日历

对 R-RISK / R-DELAY 命中的里程碑，建 due 前 3 天提醒：

```bash
cgpool calendar create "PR-xxx <里程碑> 交付提醒" --at <due-3天 ISO时间> \
  --kind agent_task --assignee <pmId> --prompt "复查 /projects/PR-xxx/assessment 与干系人"
cgpool card add <boardId> "PR-xxx 风险跟进" --column <colId> --assign <pmId> \
  --description "assessment 风险项与调度决策位"
```

（确切参数以 `cgpool help` 为准；创建失败如实报告，不得谎称已建。）

**中间结论**：已创建的日历/卡片 ID（或失败说明）。

## Non-negotiables（硬性约束）

1. **虚构声明**：demo 项目与译员全部虚构（「示例-」前缀）；禁止输入真实人员信息做外部演示。
2. **服务不可达即停**：`MOCK_SERVICE_UNREACHABLE`（exit 2）→ 停段说明，不编造。
3. **数字唯一来源**：进度/字数/评级一律来自 API，引用注明来源（`（来源：/projects/XM20260114/assessment）`）。
4. **调度人工门槛**：候选仅供参考，指派动作必须 PM 确认；技能不得声称已完成指派。
5. **外发硬门槛**：客户可见的周报必须 compliance_check.py exit 0 + 人工复核卡。
6. **边界声明**：不替代 PM 决策、商务改期谈判与法务审核。

## 文件导航

| 文件 | 何时用 |
|---|---|
| `scripts/pm.sh` | 全部段落调 project_mock |
| `scripts/compliance_check.py` | 第 3 段外发版本扫描（复用 account-advisor 词库副本） |
| `references/weekly-template.md` | 第 3 段周报模板 |
