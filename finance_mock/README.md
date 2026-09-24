# finance_mock — 家庭财务数据 Mock 服务

为「客户财务分析 + 保险顾问」对话流程提供家庭财务数据与缺口测算的独立 mock 服务。
Go 标准库实现（`net/http` + `embed`），无第三方依赖。

> ⚠️ **全部为虚构演示数据**：人物、身份证号、保单号、金额均为杜撰，不对应任何真实个人或机构，仅供 demo 与联调。

## 启动

```bash
cd finance_mock
go run .                      # 默认 -addr :8891 -fixtures ./fixtures
go run . -addr :8893          # 端口被占时换端口
go run . -token secret123     # 开启 Bearer 鉴权（默认不鉴权）
```

- `-addr`：监听地址，默认 `:8891`
- `-fixtures`：fixtures 目录，默认 `./fixtures`；目录下存在 `households.json` 时优先生效，否则使用编译内嵌副本
- `-token`：非空时要求 `Authorization: Bearer <token>`

## 数据概况（9 个家庭）

| ID | 家庭 | 城市 | 类型 | 核心特征 |
|---|---|---|---|---|
| H-001 | 张伟家 | 天津·和平区 | 中产三口 | 双职工、有房贷、教育/养老/换房三目标（基准家庭） |
| H-002 | 陈晓芸家 | 成都·武侯区 | 单亲家庭 | 教师+初中生、租房、老家房仍在还贷 |
| H-003 | 刘志强家 | 长沙·雨花区 | 个体户夫妻 | 餐饮个体、居民社保、商铺贷、留学+养老目标 |
| H-004 | 王浩家 | 杭州·西湖区 | 新婚双职工 | 租房无孩无负债、攒购房首付 |
| H-005 | 赵磊家 | 北京·海淀 | 二孩中产 | 单收入、高房贷、先生有重疾+定寿 |
| H-006 | 孙建国家 | 西安·雁塔区 | 临退休夫妻 | 国企、无贷、大额存单+国债、无商业保单 |
| H-007 | 陆远家 | 上海·徐汇 | 自由职业 | 单身设计师、灵活就业社保、股票占比高、无保单 |
| H-008 | 郑国栋家 | 宁波·鄞州 | 企业主家庭 | 经营贷、股权（单列不计流动资产）、传承/留学/养老目标 |
| H-009 | 赵和平家 | 青岛·市北区 | 二孩三代同堂 | 私企中层转岗焦虑、哮喘小儿核保、马拉松跑者、岳母投保的增额寿 |

## 响应包络

成功：

```json
{"data": <payload>, "mock": true, "generated_at": "2026-02-11T08:00:00Z"}
```

失败：`{"error": "<原因>"}` + 状态码（400 参数缺失/非法、401 鉴权失败、404 未找到、405 方法不符）。

家庭档案响应另带来源约定：`source` 语义为 `mock:fixtures/households.json#<household_id>`（数据一律来自该 fixtures 文件）。

## 端点

### GET /healthz

```bash
curl -s localhost:8891/healthz
# {"data":{"ok":true},"mock":true,...}
```

### GET /households

家庭概要列表（9 条）：

```bash
curl -s localhost:8891/households | jq '.data|length'   # 9
```

| 字段 | 类型 | 含义 |
|---|---|---|
| household_id | string | 家庭 ID（H-001…H-008） |
| family_name | string | 家庭名称 |
| residence_city | string | 常驻城市 |
| tags | string[] | 家庭标签 |
| member_count | int | 成员数 |

### GET /households/{id}

完整家庭档案，字段：

| 字段 | 含义 |
|---|---|
| household_id / family_name / residence_city / tags | 同上 |
| income_stability | 收入稳定性：体制内 / 企业 / 自由职业 |
| tax | 个税专项附加口径：children（子女数）、elderly_only_child（独生子女赡养）、housing（rent/loan/none） |
| members[] | 成员：name, id_card, age, gender, occupation, occupation_class(1-4类), marital_status, education, residence{city,district,years}, housing{tenure:自有无贷/自有的贷/租房, city}, vehicles[{model,purchase_year,value}], smoker, health_flags[], social_security{type:职工/居民/灵活就业/无, city, base, personal_monthly}, housing_fund_monthly, annual_income(税前), group_insurance[], elderly_support{count,monthly} |
| private_equity | 可选。经营性股权 {name, valuation, note}；**不计入流动资产**（仅 H-008） |
| monthly_income_total | 家庭税后月收入 |
| annual_bonus | 家庭年终奖 |
| monthly_expenses | {mortgage(房贷或房租), education, living, insurance, other} |
| deposits[] | 存款 {bank, product, amount, rate, maturity} |
| wealth_mgmt[] | 银行理财 {name, risk_level, amount, benchmark, maturity, pnl_pct} |
| funds[] | 基金 {name, code, amount, cost, value, pnl_pct}（缺口计算用 value 现值） |
| stocks[] | 股票 {name, amount(现值), pnl_pct} |
| bonds[] | 国债 {name, amount, rate, term} |
| liabilities[] | 负债 {type, balance, rate, remaining_years, monthly_payment} |
| policies[] | 保单 {policy_no, holder, insured, type, insurer, sum_assured, annual_premium, payment_years, effective_date, cash_value, status, notes} |
| goals[] | 目标 {type: education/retirement/housing/medical/legacy, target_value_pv, target_year, note} |

```bash
curl -s localhost:8891/households/H-001 | jq '.data.members[0].residence'
# {"city":"天津","district":"和平区","years":10}
```

### GET /lookup?id_card=<身份证号> | /lookup?name=<姓名>

按身份证号或成员姓名定位家庭与成员（对话入口；未命中 404；两者都给时 id_card 优先）。
`name` 为精确匹配（24 个成员名全局唯一），返回里自带 `id_card` 回填，后续链路照常用身份证号：

```bash
curl -s 'localhost:8891/lookup?id_card=110101198801011234' | jq '.data'
# {"household_id":"H-001","family_name":"张伟家","member_name":"张伟",
#  "age":38,"residence_city":"天津","social_security":{"type":"职工","city":"天津"}}
curl -s 'localhost:8891/lookup?name=赵和平' | jq '.data | {household_id, member_name, id_card}'
# {"household_id":"H-009","member_name":"赵和平","id_card":"370203198503104231"}
```

### GET /households/{id}/gap

保障缺口计算。**公式固定在服务端代码中，调用方（含 LLM）不得心算替代**：

- `life_gap = max(0, 期限类贷款余额 + Σ教育目标现值 + 10×年支出 − 流动资产 − Σ已有寿险保额)`
  - 流动资产 = 存款 + 理财 + 基金现值 + 股票现值 + 国债（不含房产/车辆/股权）
  - 期限类贷款 = liabilities 中房贷/商铺贷/经营贷/车贷等；信用卡分期与消费贷不计
- `critical_illness_gap = max(0, 3×家庭年收入(税前) − Σ已有重疾保额)`
- `accident_gap = max(0, 5×年支出 − Σ已有意外保额)`
- `medical_status[]`：每位 18 岁以上成员是否已有医疗险（`has_major_medical`）
- `underwriting_flags[]`：`health_flags` 非空或 `occupation_class>=3` 的成员（供核保规则使用）

响应携带 `assumptions`（公式与参数回显）与 `inputs`（参与计算的原始数），便于审计。

```bash
curl -s localhost:8891/households/H-001/gap | jq '.data | {life_gap, critical_illness_gap, accident_gap}'
# {"life_gap":3220000,"critical_illness_gap":1590000,"accident_gap":1560000}
curl -s localhost:8891/households/H-001/gap | jq '.data.underwriting_flags'
# [{"member":"李娜","health_flags":["甲状腺结节3级"],"occupation_class":1}]
```

### GET /households/{id}/projections?rate=2.5

目标测算（默认 `rate=2.5`，单位为百分点；`n = target_year − 当前年份`）：

- `target_fv = target_value_pv × (1+r)^n`
- `asset_fv = 流动资产 × (1+r)^n`
- `required_monthly = max(0, target_fv − asset_fv) × (r/12) / ((1+r/12)^(12n) − 1)`（n=0 或 r=0 时退化为线性均摊/直接差额）

```bash
curl -s 'localhost:8891/households/H-001/projections?rate=2.5' | jq '.data.goals[] | {type, target_fv, asset_fv, funding_gap_fv, required_monthly}'
```

### GET /households/{id}/assessment

机械规则产出的风险项与信息缺口（技能据此逐条解读与建议；本端点只产出可引用的事实）：

- `risk_items[]`：`{id, category, severity(high/medium/low), member, evidence, rule, impact, advice_hint}`
  - 规则：健康标记核保（high）、职业类别≥3（medium）、吸烟、单一收入家庭（high）、自由职业收入波动（medium）、
    负债刚性 >40%/30-40%、应急金 <3/6 个月、三类保障缺口（/gap 同源）、成人无百万医疗（high）、
    顶梁柱无保单（high）、保费负担率偏离 5%-15%（双十参考）、赡养责任、目标资金缺口（/projections 同源）
- `data_gaps[]`：`{id, field, why_needed, how_to_collect, affects}`（房产市值、社保缴费年限、公积金余额、
  保单受益人、父母医疗状况、企业或有负债——按字段存在性机械判定）
- 按 severity 排序；响应 `assumptions` 注明全部阈值

```bash
curl -s localhost:8891/households/H-001/assessment | jq '.data.risk_items[] | {id, severity}'
curl -s localhost:8891/households/H-001/assessment | jq '.data.data_gaps[].field'
```

## 测试

```bash
cd finance_mock && go test ./...
```

覆盖：H-001 缺口对账（life_gap=322 万、underwriting_flags 恰含李娜）、身份证双索引、 projections 公式（含全 funded 与合成欠 funded 用例）、assessment（李娜健康核保 high、三类缺口、H-007 顶梁柱无保单/自由职业、data_gaps 存在性判定、H-008 股权缺口）、HTTP 层（包络/404/400）。
