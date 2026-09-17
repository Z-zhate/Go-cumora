# insurance_mock — 保险/金融产品 Mock 服务

为「客户财务分析 + 保险顾问」对话流程提供产品检索、对比与利益测算的独立 mock 服务。
Go 标准库实现（`net/http` + `embed`），无第三方依赖。

> ⚠️ **模拟数据，非真实产品，不构成投保建议**。所有产品与发行方均为「示例-」打标的虚构条目（示例-平安人寿 / 示例-太保人寿 / 示例-泰康人寿 / 示例-友邦人寿 / 示例-招商银行 / 示例-华夏基金 等）。

## 启动

```bash
cd insurance_mock
go run .                      # 默认 -addr :8892
go run . -addr :8894          # 端口被占时换端口
go run . -token secret123     # 开启 Bearer 鉴权（默认不鉴权）
```

## 产品构成（恰好 50 条）

| 大类 | 类别 | 数量 | ID 前缀 |
|---|---|---|---|
| 保险（35） | 重疾 | 8 | `P-CI-001…008` |
| | 百万医疗 | 8 | `P-ME-001…008` |
| | 定期寿险 | 6 | `P-TL-001…006` |
| | 增额终身寿 | 5 | `P-SL-001…005`（缩写 SL） |
| | 年金 | 5 | `P-AN-001…005` |
| | 意外 | 3 | `P-AC-001…003` |
| 金融（15） | 银行理财 | 5 | `W-WM-001…005` |
| | 公募基金 | 5 | `W-FD-001…005` |
| | 存款 | 3 | `W-DP-001…003` |
| | 国债 | 2 | `W-BD-001…002` |

## 响应包络

```json
{"data": <payload>, "mock": true, "generated_at": "...", "disclaimer": "模拟数据，非真实产品，不构成投保建议"}
```

失败：`{"error":"..."}` + 400/401/404/405。

## 数据字典

**保险类产品字段**：

| 字段 | 含义 |
|---|---|
| id / name / insurer / category / tags / description | 标识与检索字段 |
| min_age / max_age | 投保年龄范围 |
| waiting_period_days | 等待期（意外险 0） |
| health_notice | 是否有健康告知（意外险 false，JSON 中省略） |
| coverage_period / payment_years | 保障期间 / 默认缴费期（年） |
| base_rate_per_k | 各年龄段每千元保额年费率（元）：`0-17 / 18-30 / 31-40 / 41-50 / 51-60` |
| annual_fee_by_age | 仅百万医疗：按年龄段固定年费（元），与保额无关（保额统一 200 万，`sum_assured`） |
| guaranteed_rate | 仅储蓄类：增额终身寿 0.025、年金 0.028 |
| exclusions[] | 责任免除 |
| clause_refs[] | 条款引用 {clause_id, title} |
| suitability | {income_range, family_stage} 适用人群 |
| underwriting_rules[] | 类别级核保演示口径 {match, conclusion, note}：客户健康/职业标记 → 核保结论（推荐理由引用处，**原文引用**） |
| recommends_for.gap_type | 产品主填缺口：ci / medical / life / accident / savings-legacy / savings-retirement / savings-education |
| suitable_goals[] | 仅金融产品：适配目标 education/retirement/housing/medical/legacy |

**金融类产品字段**：id / name / issuer / category / risk_level(R1-R3) / amount_min / term / benchmark_return / liquidity / description。

## 定价与 IRR 公式（服务端固定，禁止调用方心算）

- **保险年保费** = `base_rate_per_k[age_band] × 保额/1000 × insurer_factor`
  - `insurer_factor`：示例-平安 1.0、示例-太保 1.1、示例-泰康 0.95、示例-友邦 1.2
- **百万医疗**：按 `annual_fee_by_age` 固定年费：300 / 600 / 1200 / 2600 / 4800 元
- **利益测算（增额终身寿/年金）**：`cv[0]=0`；缴费期内 `cv[y] = cv[y-1]×(1+g) + annual_premium`，缴费期后 `cv[y] = cv[y-1]×(1+g)`；`g = guaranteed_rate`
- **IRR**：对「第 20 年退保」情景在 `[-0.5, 0.5]` 上二分求解 `Σ premium_t/(1+r)^t = cv[20]/(1+r)^20`（100 次迭代或步长 <1e-9）；数学上精确根 = g，故 `irr ∈ [g−0.005, g]`

## 端点

### GET /healthz

### GET /products?query=&category=&insurer=&page=&page_size=

- `query`：对 `name + category + tags + description` 做**大小写不敏感子串匹配**
- `category` / `insurer`（或 `issuer` 值）：精确匹配
- 分页从 1 起，`page_size` 默认 10、上限 50

```bash
curl -s 'localhost:8892/products?query=重疾' | jq '.data.total'          # 8
curl -s 'localhost:8892/products?category=增额终身寿&page_size=50' | jq '.data.total'  # 5
```

响应 `data`: `{total, page, page_size, items:[概要]}`；概要 = id/name/category/issuer/tags/description/risk_level。

### GET /search?q=

与 `/products?query=` 等价的简写：

```bash
curl -s 'localhost:8892/search?q=养老' | jq '.data.items[].name'
```

### GET /products/{id}

全字段 + `premium_table`（预展开示例保费：30 岁 50 万保额、40 岁 50 万保额；百万医疗为固定年费；储蓄类无表）：

```bash
curl -s localhost:8892/products/P-CI-001 | jq '.data.premium_table'
# [{"age":30,"age_band":"18-30","sum_assured":500000,"annual_premium":1750},
#  {"age":40,"age_band":"31-40","sum_assured":500000,"annual_premium":2750}]
```

### GET /products/compare?ids=a,b,c

按**请求顺序**返回各产品全字段数组；最多 5 个（超出 400）、重复 id 400、未知 id 404：

```bash
curl -s 'localhost:8892/products/compare?ids=P-CI-001,P-ME-001' | jq '.data[].id'
```

响应还带 `premium_table`（预展开示例保费；savings 类 null）——推荐理由的预算适配直接引用：

```bash
curl -s 'localhost:8892/products/compare?ids=P-CI-001,P-ME-001' | jq '.data[] | {id, premium_table}'
```

### GET /kb?product_id=&type=&q=

产品知识库（条款要点/核保口径/理赔要点/保全要点/利益口径），推荐理由的条款论据**必须引用条目 ID**：

- `product_id`：精确匹配，**默认附带 GENERAL 通用条目**（跨产品总则），`general=false` 关闭附带
- `type`：条款要点/核保口径/理赔要点/保全要点/利益口径
- `q`：对 title+content+tags 的不敏感子串

```bash
curl -s 'localhost:8892/kb?product_id=P-SL-001' | jq '.data.items[].id'
curl -s 'localhost:8892/kb?q=甲状腺' | jq '.data.items[] | {id, type, title}'
```

### GET /products/{id}/illustration?age=&annual_premium=&payment_years=

仅储蓄类（增额终身寿/年金），其他类别 400。

- `cash_values[i]` = 第 i+1 年末现金价值；测算年限 = min(30 年, 被保人 80 岁)
- `total_paid` = annual_premium × payment_years
- `irr` = 第 20 年退保情景年化 IRR

```bash
curl -s 'localhost:8892/products/P-SL-001/illustration?age=35&annual_premium=50000&payment_years=10' \
  | jq '.data | {irr, total_paid, cv10: .cash_values[9]}'
# irr ≈ 0.025, total_paid = 500000, cv10 ≈ 560171.69
```

## 测试

```bash
cd insurance_mock && go test ./...
```

覆盖：50 条计数与类别构成、ID 前缀规则与「示例-」打标、搜索命中数（query=重疾 ≥8、增额终身寿 =5、大小写不敏感）、定价确定性（费率×保额×发行方系数）、illustration 递推与 IRR 区间、compare 顺序、HTTP 层（包络/disclaimer/分页/400/404）。
