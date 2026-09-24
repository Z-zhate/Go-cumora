---
name: sales-warroom
description: 新译科技销售作战室（mock 数据通路版）。当用户提出销售周会 agenda、管线周报、
  线索分层分布、停滞 deal 盘点、跟进分派、丢单复盘类请求时使用。零新 mock：全部汇总
  customer_mock 与 crm_mock 既有端点；分派动作须人工确认。
---

# 销售作战室（NewTranx Mock 数据通路版）

每周一 agenda 流程：汇总线索/客户/跟进三路数据 → 管线周报 → 卡片分派 owner。
**零新 mock**——只依赖 `customer_mock`（:8894）与 `crm_mock`（:8893）既有端点。

> **服务不可达时明确报错（MOCK_SERVICE_UNREACHABLE），绝不编造管线数字。**
> 全部客户/线索/沟通记录均为虚构演示数据。

## 周一 agenda（4 步，每步给中间结论）

```
① 汇总    → /leads 分层分布 + /customers renew≤90d 清单 + crm open_follow_ups
② 周报    → 新线索数/分层/停滞项/复盘条目 → 落盘
③ 分派    → 每个行动项一张卡，指派 owner（人工确认）
④ 回顾    → 上周卡完成情况（从看板导出/人工带入口径）
```

## ① 汇总

```bash
bash scripts/fetch.sh "/leads"                          # 线索池
bash scripts/fetch.sh "/customers"                      # 客户总表（renew_date 字段）
bash scripts/crm.sh "/customers/KH2025xxx/timeline"        # 逐客户未闭环（对 renew≤90d 客户）
```

- 线索分层分布：调用 `/leads/<id>/score` 逐条打分（或引用上次缓存的分档结果），输出 A/B/C 计数
- 续约高危清单：从 `/customers` 过滤 renew_date 距今 ≤90 天的客户（**天数来自
  `/customers/<id>/health` 的 evidence.days_until_renew，逐个核对，禁止心算**）
- 未闭环跟进：高危客户的 timeline.open_follow_ups 逐条列出（promised_at 逾期标红）

**中间结论**：三路数据汇总表。

## ② 管线周报

按 `references/weekly-template.md` 六节落盘：

1. 管线总览（线索数/分层/新增）
2. 续约高危清单（客户/天数/风险项 ID）
3. 停滞项（超 14 天无 timeline 更新的客户/线索——**列出待人工确认**，mock 无时间戳聚合端点，
   以最近 occurred_at 人工比对）
4. 未闭环承诺清单（promised_at 逾期）
5. 丢单/复盘条目（本周新增，人工带入口径）
6. 下周行动 + 待确认清单 + 四件套

外发版本过 `python3 scripts/compliance_check.py <落盘文件>`（exit 0 才可外发）。

**中间结论**：周报路径 +（如外发）合规命中数。

## ③ 卡片分派

每个行动项一张卡：

```bash
cgpool card add <boardId> "【作战室】<客户/线索> <动作>" --column <colId> \
  --assign <ownerId> --description "数据依据（端点/风险项 ID）+ 截止"
```

owner 由用户在对话中指定；**技能不得自行指派**。创建失败如实报告。

**中间结论**：已建卡片清单（ID + owner）+ 待指派项。

## ④ 回顾

对照上周行动项逐条勾销（完成/顺延/取消 + 原因），更新到下周周报的「复盘条目」。

**中间结论**：完成率 + 顺延原因汇总。

## Non-negotiables（硬性约束）

1. **虚构声明**：全部管线数据为虚构演示；真实 CRM 数据接入须脱敏并经甲方确认。
2. **服务不可达即停**：`MOCK_SERVICE_UNREACHABLE`（exit 2）→ 停段说明，不编造。
3. **数字唯一来源**：分层/天数/未闭环一律来自 API（/leads/{id}/score、/health evidence、timeline），注明来源。
4. **停滞判定人工确认**：mock 无聚合端点的口径（如 14 天停滞）列出计算依据，待人工确认后才进周报结论。
5. **分派人工门槛**：owner 必须用户指定；技能不自行指派。
6. **边界声明**：周报不替代销售管理层判断；丢单复盘以人工口径为准。

## 文件导航

| 文件 | 何时用 |
|---|---|
| `scripts/fetch.sh` | ①汇总 customer_mock（/leads、/customers、/health） |
| `scripts/crm.sh` | ①汇总 crm_mock（timeline/open_follow_ups） |
| `scripts/compliance_check.py` | ②外发版周报扫描 |
| `references/weekly-template.md` | ②周报模板 |
