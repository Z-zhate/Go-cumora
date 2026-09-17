# 字段字典与参数映射（mock ↔ CN 脚本）

> 一切以 API 返回为准；本文仅解释字段含义与公式出处。

## finance_mock（:8891，env `FINANCE_MOCK_URL`）

| 字段（响应路径） | 中文含义 |
|---|---|
| data.household_id / family_name / residence_city | 家庭 ID / 名称 / 常驻城市 |
| data.tags / income_stability | 家庭标签 / 收入稳定性（体制内·企业·自由职业） |
| data.tax.children / elderly_only_child / housing | 子女数 / 独生子女赡养 / 住房情况（rent·loan·none） |
| data.members[].id_card / age / occupation_class | 成员身份证号 / 年龄 / 职业类别（1-4 类） |
| data.members[].residence{city,district,years} | 常住地（参保城市取 city） |
| data.members[].housing.tenure | 住房：自有无贷 / 自有的贷 / 租房 |
| data.members[].social_security{type,city,base,personal_monthly} | 社保：类型（职工·居民·灵活就业·无）/ 参保城市 / 缴费基数 / 个人月缴 |
| data.members[].housing_fund_monthly | 公积金月缴存（单位+个人） |
| data.members[].annual_income | **税前**年收入（元） |
| data.members[].health_flags[] | 健康告知异常（核保输入） |
| data.members[].group_insurance[] | 公司团险 |
| data.members[].elderly_support{count,monthly} | 赡养老人（人数/月支出） |
| data.private_equity | 经营性股权（**不计入流动资产**，仅 H-008） |
| data.monthly_income_total / annual_bonus | 家庭**税后**月收入 / 年终奖 |
| data.monthly_expenses{mortgage,education,living,insurance,other} | 月支出（mortgage=房贷或房租） |
| data.deposits / wealth_mgmt / funds / stocks / bonds | 存款 / 银行理财 / 基金（用 value 现值）/ 股票（amount=现值）/ 国债 |
| data.liabilities[]{type,balance,rate,remaining_years,monthly_payment} | 负债 |
| data.policies[]{type,sum_assured,annual_premium,insured,status} | 保单（缺口只计 status=有效） |
| data.goals[]{type,target_value_pv,target_year} | 目标（education·retirement·housing·medical·legacy，现值口径） |

### /gap 公式（服务端固定，引用不得重算）


### /households/{id}/assessment（风险项与信息缺口，机械产出）

| 字段 | 含义 |
|---|---|
 | risk_items[].id / category / severity | 风险项标识 / 类别（健康核保·职业类别·收入结构·负债·流动性·保障缺口·预算·家庭责任·目标资金）/ high·medium·low |
 | risk_items[].member / evidence | 涉及成员 / 命中规则的原始字段与数值（**引用时不得改写**） |
 | risk_items[].rule / impact / advice_hint | 命中规则 / 影响 / 建议方向（技能据此逐条解读并细化建议） |
 | data_gaps[].field / why_needed / how_to_collect / affects | 缺失信息 / 为何需要 / 采集方式 / 影响的测算项 |

规则阈值：负债刚性 >40% high、30-40% medium（CN 口径）；应急金 3 个月普线、有房贷或子女 6 个月；保费负担率参考双十原则 5%-15% 区间外提示；三类缺口与 medical_status 直接来自 /gap 同源计算。

- 流动资产 = 存款 + 理财 + 基金现值 + 股票现值 + 国债
- `life_gap = max(0, 期限类贷款余额 + Σ教育目标现值 + 10×年支出 − 流动资产 − Σ已有寿险保额)`
- `critical_illness_gap = max(0, 3×家庭年收入(税前) − Σ已有重疾保额)`
- `accident_gap = max(0, 5×年支出 − Σ已有意外保额)`
- `underwriting_flags`：health_flags 非空 或 occupation_class ≥ 3 的成员
- 响应携带 `assumptions`（公式参数）与 `inputs`（原始数）——报告引用时注明

### /projections?rate=2.5 公式

- `target_fv = target_value_pv×(1+r)^n`；`asset_fv = 流动资产×(1+r)^n`
- `required_monthly = max(0, target_fv − asset_fv)×(r/12)/((1+r/12)^(12n)−1)`（r=rate/100，n=目标年−当年）

## insurance_mock（:8892，env `INSURANCE_MOCK_URL`）

| 字段 | 中文含义 |
|---|---|
| insurer / issuer | 保险发行方 / 金融发行方（均「示例-」虚构） |
| base_rate_per_k | 每千元保额年费率（年龄段 0-17/18-30/31-40/41-50/51-60） |
| annual_fee_by_age / sum_assured | 百万医疗固定年费 / 统一保额 200 万 |
| guaranteed_rate | 储蓄类保证利率（增额终身寿 0.025、年金 0.028） |
| waiting_period_days / health_notice | 等待期天数 / 是否健康告知 |
| exclusions[] / clause_refs[] / suitability | 责任免除 / 条款引用 / 适用人群 |
| risk_level / amount_min / term / benchmark_return / liquidity | 金融产品风险等级(R1-R3)/起购/期限/基准收益/流动性 |

### 定价与 IRR

- 年保费 = `base_rate_per_k[age_band] × 保额/1000 × insurer_factor`（平安 1.0/太保 1.1/泰康 0.95/友邦 1.2）
- illustration：`cv[y] = cv[y-1]×(1+g) + annual_premium`（缴费期内），其后纯复利；IRR = 第 20 年退保情景二分解，`irr ∈ [g−0.005, g]`

### insurance_mock 新增字段（推荐理由引用源）

| 字段 | 含义 |
|---|---|
 | products[].underwriting_rules[]{match, conclusion, note} | 类别级核保演示口径：客户健康/职业标记 → 核保结论映射（推荐理由卡的核保结论**原文引用**处） |
 | products[].recommends_for.gap_type | 产品主填缺口类型：ci / medical / life / accident / savings-legacy / savings-retirement / savings-education |
 | products[].suitable_goals[] | 金融产品适配目标（education/retirement/housing/medical/legacy） |
 | compare 响应[].premium_table | 预展开示例保费（30 岁/40 岁 50 万保额；savings 类 null），预算适配直接引用 |

## crm_mock（:8893，env `CRM_MOCK_URL`）

| 字段 | 含义 |
|---|---|
| interactions[].household_id / member_name / id_card | 关联 finance_mock 家庭/成员（含身份证号） |
| channel / direction / staff_name / staff_role | 电话·微信·面谈·邮件 / 外呼·来访·跟进 / 员工与角色 |
| occurred_at / topic / summary / transcript[] | 时间 / 主题 / 摘要 / 对话明细 {speaker, text} |
| recommendations_made[] | {product_id, product_name, sum_assured, annual_premium, customer_reaction}（关联 insurance_mock） |
| customer_mentions | 客户提及六类：family / income / assets / liabilities / health / plans（**线索载体**） |
| follow_up / tags | {promised_at, note} 承诺跟进 / 标签 |
| /customers/{id}/timeline | total、first_contact、last_contact、open_follow_ups[]、channels |
| /interactions?q= | 大小写不敏感子串（summary+topic+transcript+mentions+tags+推荐）；可与 household_id/id_card/member/channel/staff/from/to 组合 |

### 检索与出入分析口径

- 检索结果按 occurred_at 升序；组合过滤（人+关键字）用于"围绕某个疑点反查该客户全部相关沟通"。
- **出入分析**（记录 vs 档案）只列待确认清单，不改写档案数字；每条注明记录出处（ID/时间）。

## CN 脚本参数 ↔ mock 字段映射

| 脚本参数 | mock 来源 |
|---|---|
| financial_health.py `--emergency-months` | `/gap → inputs.liquid_assets` ÷ Σmonthly_expenses |
| `--saving-rate` | (monthly_income_total − Σmonthly_expenses) ÷ monthly_income_total |
| `--debt-ratio` | Σliabilities.monthly_payment ÷ monthly_income_total |
| `--mortgage-to-networth` | 房贷 balance ÷ 净资产（房产估值缺失→列入假设） |
| `--coverage-multiple` | Σ寿险 sum_assured ÷ Σannual_income |
| `--premium-ratio` | Σpolicies.annual_premium ÷ Σannual_income |
| `--allocation-match` | (stocks + 股票型基金) ÷ 流动资产 vs (100−户主年龄)% |
| `--income-stability` | 体制内 1.0 / 企业 0.5 / 自由职业 0.3 |
| social_insurance_tax.py `--city` | 成员 residence.city（天津已核实，其余 ⚠️ 待核对） |
| `--salary` / `--bonus` | 成员 annual_income÷12 / annual_bonus 按贡献分摊（缺省均摊，列入假设） |
| `--children` / `--elderly-only-child` | tax.children / tax.elderly_only_child |
| `--rent` / `--mortgage` | tax.housing = rent / loan |
| insurance_gap.py 各参数 | 与 /gap 输入同名口径（仅交叉复核，冲突以 /gap 为准） |
