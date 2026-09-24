---
name: renewal-cs
description: 新译科技续约与客服助手（mock 数据通路版）。当用户提出续约健康检查、工单情感分析、
  续约策略卡、年框到期跟进、客户挽留类请求时使用。usage_pct/nps/工单情感一律引用机械字段，
  禁止编造；策略卡须人工确认后执行。
---

# 续约与客服助手（NewTranx Mock 数据通路版）

数据拉取 → 续约健康检查 → 续约策略卡 → 报告落盘与复核。
数据来自 `customer_mock`（:8894）与 `crm_mock`（:8893）。

> **服务不可达时明确报错（MOCK_SERVICE_UNREACHABLE），绝不编造用量与工单数据。**
> 全部客户与工单均为虚构演示数据。

## 工作流总览（4 段，严格按序，每段给中间结论）

```
第 0 段   数据拉取    → /customers/{id} + /tickets + crm timeline
第 1 段   健康检查    → usage_pct / negative 票占比 / NPS / 未闭环 follow_up
第 2 段   策略卡      → 动作 + 话术 + 升级条件
第 3 段   报告与复核  → 落盘 + compliance_check → 人工复核卡
```

触发器与日历沿用 account-advisor 第 4 段（renew ≤90 天建续约沟通日历）。

## 第 0 段：数据拉取

```bash
bash scripts/fetch.sh "/customers/<id>"               # 档案与合同
bash scripts/fetch.sh "/customers/<id>/tickets"       # 工单聚合（total/by_sentiment/recent）
bash scripts/crm.sh "/customers/<id>/timeline"        # 沟通时间线 + 未闭环跟进
bash scripts/fetch.sh "/customers/<id>/health"        # 机械风险项（R-RENEW 等）
```

**中间结论**：客户身份 + 四类数据拉取结果清单。

## 第 1 段：续约健康检查

四项机械指标（全部引用字段，不改写；来源标注端点）：

| 指标 | 来源 | 危险口径 |
|---|---|---|
| 合同用量 usage_pct | `/customers/{id}` | <40 高危 / 40–59 偏低（null → 待确认，D-USAGE） |
| 负面工单占比 | `/customers/{id}/tickets` 的 `by_sentiment` | negative 占比 >40% 高危（如 KH2025031：3/5） |
| NPS | `/customers/{id}` | ≤6 贬损区间（null → 待确认，D-NPS） |
| 未闭环 follow_up | crm `/customers/{id}/timeline` 的 open_follow_ups | 有过期未兑现承诺 → 优先关闭 |

结合 `/health` 的 R-RENEW（≤90 天）/ R-RENEW-PLAN（91–180 天）给续约窗口判断。

**中间结论**：四指标表 + 续约窗口 + 风险等级（高危/关注/健康）。

## 第 2 段：续约策略卡

按风险等级产出策略卡（**动作 + 话术 + 升级条件**）：

- **高危**（多指标命中）：先止损再谈续约——根因回访（负面工单逐条回应）→ 改进承诺书 → 高层拜访；话术围绕"问题清单+解决时间表"；升级条件：负面工单再增或回访爽约 → 升级客户成功负责人
- **关注**：用量爬坡方案 + 案例价值证明；升级条件：竞品介入信号（R-FLAG）→ 竞争应对包
- **健康**：常规续约节奏——价值回顾（引 timeline 里程碑）+ 扩购话题（goals 字段）

话术给 2-3 句可直接说的话（顾问口吻），引用具体数据时带来源标注。

**中间结论**：策略卡（动作/话术/升级条件）+ 待人工确认项。

## 第 3 段：报告与复核

按六节落盘 Markdown（概况/健康检查/策略卡/工单明细/节奏/下一步）+ 四件套。

```bash
python3 scripts/compliance_check.py <落盘文件>
cgpool card add <boardId> "【待复核】<客户>续约策略" --column <colId> \
  --assign <csOwnerId> --description "合规 exit 0；策略卡需人工确认后执行"
```

（确切 cgpool 参数以 `cgpool help` 为准；创建失败如实报告。）

**中间结论**：报告路径 + 合规命中数 + 复核卡 ID。

## Non-negotiables（硬性约束）

1. **虚构声明**：demo 客户与工单全部虚构；真实工单数据先脱敏再进流程。
2. **服务不可达即停**：`MOCK_SERVICE_UNREACHABLE`（exit 2）→ 停段说明，不编造。
3. **数字唯一来源**：用量/占比/NPS/工单数一律引用 API 字段并注明来源（`（来源：/customers/KH2025031/tickets）`）。
4. **对外文本硬门槛**：发客户的任何内容 compliance_check.py exit 0 + 人工复核卡。
5. **隐私**：真实接入先脱敏，不写日志、不出网。
6. **边界声明**：不替代客户成功负责人决策与商务谈判。

## 文件导航

| 文件 | 何时用 |
|---|---|
| `scripts/fetch.sh` | 第 0 段调 customer_mock |
| `scripts/crm.sh` | 第 0 段调 crm_mock 时间线 |
| `scripts/compliance_check.py` | 第 3 段对外文本扫描 |
