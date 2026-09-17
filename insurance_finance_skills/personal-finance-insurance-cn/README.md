# personal-finance-insurance-cn

面向**中国大陆个人与家庭**的财务体检 + 保险保障分析 Agent Skill。Claude Code 与 Codex 通用。

## 为什么需要它

市面上的 finance / insurance 类 skill 几乎全部基于美国口径（401k / IRA / ACA / Social Security / HSA），
直接套用会得到严重失真的结论。本 skill 的做法是：

- **借鉴其框架**（风险自留 vs 转移四象限、需求法 vs 生命价值法 vs DIME、九维保单对比）
- **数字全部本地重算**（五险一金、个税专项附加扣除、人民币家庭负债结构、万元级保额基准）

## 核心立场

> 保险是**风险融资决策**，不是投资。先算缺口，再看产品，最后比价格。

三段式工作流，严格按序推进，**每段结束给用户一个明确的中间结论**：

```
第 1 段  财务体检      →  收入结构、现金流、资产负债、五险一金与个税
第 2 段  保障缺口测算  →  寿险/重疾/医疗/意外/失能，把"该保多少"算成数字
第 3 段  保单对比      →  固定九维横向比，落到可执行的配置清单
```

## 全国口径设计

| 项目 | 范围 |
|---|---|
| 个人所得税（起征点、七级税率、专项附加扣除标准） | **全国统一**，直接引用 |
| 五险一金险种架构、养老个人 8% | **全国统一** |
| 社保基数上下限、单位费率、公积金基数与比例、医保起付线/封顶线 | **省市级统筹**，按城市取参 |

城市参数存放在 `assets/cities.json`：

- 已收录经官方文件核实的城市（当前含**天津**，2026 年度社保 + 2025 年度公积金标准）
- 未收录城市 → 脚本走保守默认值，并在输出中标注「⚠️ 待核对」+ 给出核验路径
- **禁止把 A 市数字套到 B 市**

### 补充你的城市

复制 `cities.json` 里的 `_默认模板`，按格式填好后加入即可：

```json
"上海": {
  "year": "2025",
  "effective_from": "2025-07",
  "base_min": 0, "base_max": 0,
  "rates": {"pension_u":0.16,"pension_p":0.08,"medical_u":0.095,"medical_p":0.02,
            "unemployment_u":0.005,"unemployment_p":0.005,"injury_u":0.004},
  "large_medical_monthly": 0,
  "hf": {"base_min":0,"base_max":0,"rate_default":0.07,"rate_range":[0.05,0.12],"year":"2025"},
  "rent_tier": 1500,
  "source": "上海市人社局 XXXX 号文",
  "verified": true
}
```

官方核验路径：当地人社局官网 → 医保局官网 → 税务局 → 12333 / 12393 热线 → 国家社保公共服务平台。

## 目录结构

```
personal-finance-insurance-cn/
├── SKILL.md                                         主指令
├── README.md                                        本文件
├── references/
│   ├── 01-financial-health-check.md                 八项指标打分 + 数据收集模板
│   ├── 02-insurance-gap-sizing.md                   风险四象限 + 各险种测算口径
│   ├── 03-policy-comparison.md                      九维对比表 + 条款红线 + 投保顺序
│   └── 04-china-social-insurance-calibration.md     社保/公积金/个税校准表
├── scripts/
│   ├── social_insurance_tax.py                      五险一金 + 个税（支持 --city）
│   ├── insurance_gap.py                             保障缺口测算
│   └── financial_health.py                          财务健康打分
└── assets/
    ├── cities.json                                  城市社保/公积金参数
    └── report_template.md                           报告模板
```

## 安装

### Claude Code

```bash
# 个人级（所有项目可用）
cp -r personal-finance-insurance-cn ~/.claude/skills/

# 或项目级
cp -r personal-finance-insurance-cn .claude/skills/
```

### Codex

```bash
# 个人级（所有仓库可用）
cp -r personal-finance-insurance-cn ~/.agents/skills/

# 或仓库级
cp -r personal-finance-insurance-cn .agents/skills/
```

Codex 采用渐进式加载：先看 `name` + `description` 元数据，任务匹配时才读 `SKILL.md`，需要时再取 `references/` 与 `scripts/`。

## 使用示例

```
用 personal-finance-insurance-cn 帮我做家庭财务体检。
我在成都，税前月薪 2 万、年终奖 6 万，公积金 8%；
配偶月入 1.2 万；房贷剩 120 万、18 年；
一个孩子 5 岁；双方父母需赡养，我是独生子女；
有存款 30 万，已买重疾险 30 万。
```

```
对比这两份重疾险，重点看轻中症覆盖和多次赔付分组
```

```
帮我算算我的寿险该买多少，房贷还有 150 万
```

## 脚本用法

```bash
# 五险一金 + 个税（任意城市）
python3 scripts/social_insurance_tax.py --city 天津 --salary 20000 --bonus 60000 \
    --hf-rate 12 --children 1 --elderly-only-child --rent

# 保障缺口
python3 scripts/insurance_gap.py --income 300000 --spouse-income 150000 --debt 1200000 \
    --living 12000 --kids 1 --kids-years 16 --support 24000 \
    --liquid 400000 --existing-life 500000 --existing-ci 300000

# 财务健康打分
python3 scripts/financial_health.py --emergency-months 4 --saving-rate 0.18 \
    --debt-ratio 0.45 --mortgage-to-networth 0.6 --coverage-multiple 6 \
    --premium-ratio 0.06 --allocation-match 0.6 --income-stability 0.5
```

## 约束

- **隐私优先**：工资、保单、身份信息属高敏数据，分析前脱敏（姓名 / 身份证号 / 保单号 / 银行账号），不写日志、不上传外部服务。
- **不编造产品**：不虚构保险公司、产品名称、费率表、条款原文。缺数据标注"待用户提供"。
- **计算必须跑脚本**：个税、五险一金、保额、现值一律执行 `scripts/`，禁止心算。
- **边界**：不替代 CPA（税务）、持牌保险顾问（投保）、律师（遗产与合同）。

## 数据时效

| 时点 | 事项 |
|---|---|
| 每年 7 月 | 住房公积金缴存基数与比例新年度文件 |
| 每年 1 / 7 / 9 月 | 社保缴费基数新年度文件（各地调整月份不同，天津为 9 月） |
| 每年 12 月 1–31 日 | 个税专项附加扣除信息确认 |
| 随时 | 失业/工伤保险阶段性降费是否延续 |

**数据截止：2026-09。**
