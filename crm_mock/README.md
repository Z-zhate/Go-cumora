# crm_mock — 客户沟通记录 Mock 服务

模拟客服/销售/工作人员与 `finance_mock` 中 8 个家庭的历史沟通记录，供 AI 做线索挖掘、
客户信息核对与下一步沟通建议。Go 标准库实现，无第三方依赖。

> ⚠️ **模拟数据，非真实沟通记录**。刻意设计了三类信息：与 finance_mock **一致的确认**、
> **有出入的口径**（收入下降/兼职收入/隐藏资产与债权/新健康异常/未来负债）、
> **档案完全没有的事件**（怀孕、换城市、股权调整、海外项目）。出入仅用于线索挖掘演示。

## 启动

```bash
cd crm_mock
go run .              # 默认 -addr :8893
go run . -token s     # 可选 Bearer 鉴权
```

## 数据概况

- 19 条记录（C-001…C-019），覆盖 H-001~H-009 全部家庭，时间跨度 2025-07 ~ 2026-08
- 沟通员工：王琴（顾问）、刘璐（顾问）、陈国豪（顾问）、李彤（客服）
- 每条记录：`transcript` 对话明细（4-10 轮）、`recommendations_made`（关联 insurance_mock 产品 ID + 客户反应）、
  `customer_mentions`（family/income/assets/liabilities/health/plans 六类提及）、`follow_up`（承诺回访时间）、`tags`

## 响应包络

```json
{"data": <payload>, "mock": true, "generated_at": "...", "disclaimer": "模拟数据，非真实沟通记录"}
```

失败：`{"error":"..."}` + 400/401/404/405。

## 字段说明

| 字段 | 含义 |
|---|---|
| household_id / member_name / id_card | 关联 finance_mock 家庭与成员（含身份证号，便于按人检索） |
| channel / direction | 电话、微信、面谈、邮件 / 外呼、来访、跟进 |
| staff_name / staff_role | 沟通的员工与角色（顾问/客服） |
| occurred_at / duration_min / topic / summary | 时间（RFC3339）/ 时长 / 主题 / 摘要 |
| transcript[] | 对话明细 `{speaker: 销售\|客服\|客户, text}` |
| recommendations_made[] | 本次推荐 `{product_id, product_name, category, sum_assured, annual_premium, customer_reaction}` |
| customer_mentions | 客户提及：family / income / assets / liabilities / health / plans（自由文本短句，线索载体） |
| follow_up | `{promised_at, note}` 承诺的下次跟进 |

## 端点

### GET /healthz

### GET /interactions?household_id=&id_card=&member=&channel=&staff=&q=&from=&to=&page=&page_size=

- `q`：**大小写不敏感子串匹配**，覆盖 summary/topic/transcript 全文/customer_mentions/tags/推荐记录（人+关键字可组合）
- `household_id`、`id_card` 精确；`member`、`staff` 子串；`channel` 精确；`from`/`to` 按 occurred_at 日期（含）
- 分页从 1 起，`page_size` 默认 10 上限 50；结果按 occurred_at 升序

```bash
curl -s 'localhost:8893/interactions?q=甲状腺' | jq '.data.total'                       # 2
curl -s 'localhost:8893/interactions?household_id=H-001&q=意外险' | jq '.data.total'    # 2
curl -s 'localhost:8893/interactions?id_card=110101198801011234' | jq '.data.total'     # 3
curl -s 'localhost:8893/interactions?household_id=H-008&q=抵押' | jq '.data.items[0].summary'
```

### GET /interactions/{id}

单条完整记录（含 transcript 全文）。

### GET /customers/{id}/timeline

单个家庭按时间升序的全部记录 + 统计：

```bash
curl -s localhost:8893/customers/H-001/timeline | jq '.data | {total, first_contact, last_contact, open_follow_ups, channels}'
```

| 字段 | 含义 |
|---|---|
| first_contact / last_contact | 首次/最近沟通时间 |
| open_follow_ups[] | 未闭环的跟进承诺 `{interaction_id, promised_at, note}` |
| channels | 各渠道次数分布 |

## 测试

```bash
cd crm_mock && go test ./...
```

覆盖：19 条与 9 家庭覆盖、transcript/tags 完整性、关键字命中（甲状腺/裁员/苏州/抚养费/小产权房/小舅子/怀孕/跨境/支架/美元/股权/抵押）、人+关键字组合不跨家庭、id_card 检索、时间范围、timeline 排序与 open_follow_ups、HTTP 层。
