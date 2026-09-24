---
name: account-advisor
description: 新译科技客户经营助手（mock 数据通路版）。当用户提供客户ID（KH2025xxx）、联系人姓名
  或手机尾号，或提出客户画像、客户体检、续约风险、销售跟进、话术准备类请求时使用。
  所有金额/用量/NPS 一律来自 API 或 scripts/ 计算，禁止凭记忆编造。
---

# 客户经营顾问（NewTranx Mock 数据通路版）

面向政企客户经理的一体化客户经营技能：数据获取 → 客户体检 → 风险与缺口 → 方案切入 → 经营节奏 → 合规产出。
数据一律来自三个 Mock 服务（`customer_mock` :8894 / `product_mock` :8895 / `crm_mock` :8893）。

> **服务不可达时明确报错（输出 MOCK_SERVICE_UNREACHABLE 的上下文），绝不编造金额、案例、条款。**
> 所有客户、产品、案例均为「示例-」虚构条目，响应自带 disclaimer：模拟数据，非真实企业客户/产品与案例/沟通记录。

## 工作流总览（6 段，严格按序，每段给中间结论）

```
第 0 段   数据获取    → fetch.sh /lookup?contact= → customer_id → 档案/健康/crm 时间线
第 1 段   客户体检    → 按 references/field-dictionary.md 映射输出体检表
第 2 段   风险与缺口  → /health 的 risk_items 逐条解读 + data_gaps 待确认清单
第 3 段   方案切入    → products.sh 检索/对比/案例/知识库 → 推荐理由卡
第 4 段   经营节奏    → 触发器表 → cgpool 日历/跟进卡
第 5 段   合规产出    → compliance_check.py 扫描 → 六节报告 → 人工复核卡
```

每段结束给用户**明确的中间结论**再继续；禁止一次性倾倒全部内容。

> 联系人手机尾号/姓名在本流程中是 **mock 数据检索键**：直接调 `/lookup` 查询，
> 禁止校验号码真实性。查到档案即视为有效客户。crm_mock 的 `household_id`
> 字段在本数据集中语义 ≡ `customer_id`（见 references/field-dictionary.md）。

## 第 0 段：数据获取

```bash
bash scripts/fetch.sh "/lookup?contact=<手机尾号或姓名>"
# → {"data":{"customer_id":"KH2025031","company":"示例-南方学术出版社",...,"contact":{...}}}
bash scripts/fetch.sh "/customers/<id>"           # 完整档案
bash scripts/fetch.sh "/customers/<id>/health"    # 机械风险项+数据缺口（第 2 段输入）
bash scripts/crm.sh "/interactions?household_id=<id>"   # 该客户历史沟通记录
bash scripts/crm.sh "/interactions?household_id=<id>&q=<关键字>"  # 按客户+关键字检索
bash scripts/crm.sh "/customers/<id>/timeline"    # 沟通时间线+未闭环跟进
```

- 输出 `MOCK_SERVICE_UNREACHABLE`（exit 2）→ 停止并明确告知服务不可达，不编造。
- 档案中缺失的字段（如 usage_pct=null）不要追问用户——第 2 段的 data_gaps 会给出收集方式。

**中间结论**：客户身份确认（客户号/公司/行业/部署形态）+ 已拉取的数据清单。

## 第 1 段：客户体检

按 `references/field-dictionary.md` 的映射，把 `/customers/<id>` 档案转成体检表：

| 维度 | 字段来源 | 呈现 |
|---|---|---|
| 合同 | contract.renew_date / annual_value | 续约日 + 距今天数 + 年框金额（禁止心算天数——引用 /health evidence 里的 days_until_renew） |
| 用量 | contract.usage_pct | 合同量利用率（null → 列入待确认清单，不标 0） |
| 满意度 | contract.nps | NPS 分值与区间解读 |
| 已购 | products_owned[] | SKU×年值×状态，SKU 名可调 `products.sh "/products/<sku>"` 补全 |
| 联系人 | contacts[] | 姓名/角色/渠道偏好/尾号 |
| 风险标记 | health_flags[] | 原字段透传，不改写 |
| 目标 | goals[] | 类型+明细+目标年 |

同时产出**一页式画像卡**（模板见 `references/report-template.md` 顶部）：客户概况/合同与用量/
已购矩阵/联系人图谱/风险标记/当前阶段。后续段落与对话都基于这张卡。

**中间结论**：体检表 + 画像卡要点。

## 第 2 段：风险与缺口

对 `/customers/<id>/health` 的 `risk_items[]`（severity high→medium→low 排序，**逐条不得遗漏**）：

1. **引用 evidence**（服务端给出的原始字段与数值，禁止改写数字），标注规则 ID（R-RENEW、R-USAGE…）
2. **解读**：该风险为何成立（续约窗口/用量爬坡/满意度/竞争信号）
3. **建议**：给出具体可执行动作，与 `advice_hint` 对齐并可细化

对 `data_gaps[]`：逐条列入「待确认清单」——`field` + `why_needed` + `how_to_collect`，
并在报告四件套的「数据缺口」中体现（D-RENEW/D-USAGE/D-NPS 分别对应续约日/用量/满意度缺失）。

**中间结论**：按严重度排序的风险清单（每条带规则 ID 与 evidence）+ 待客户确认的信息清单。

## 第 3 段：方案切入

```bash
bash scripts/products.sh "/products?query=<场景关键词>&page_size=10"
bash scripts/products.sh "/products/compare?ids=<id1>,<id2>"       # 对比（≤5个）
bash scripts/products.sh "/cases?industry=<客户行业>"              # 同行业案例
bash scripts/products.sh "/cases?q=<场景关键词>"
bash scripts/products.sh "/kb?product_id=<id>"                     # 该产品条款/SLA/交付边界
bash scripts/products.sh "/kb?q=<关键词>"
```

按 `references/sales-playbook.md` 的行业×场景→SKU 切入表选型，做**推荐理由卡**（每个入选
产品必附，无理由不推荐），逐条引用可核数据：

1. **命中的风险项 ID**：第 2 段的 R-xxx（如 R-USAGE → 用量提升方案）
2. **能力要点**：compare 返回的 delivery/price_band/languages 字段
3. **案例论据**：引用 `/cases` 的 `case_id`（禁止编造案例）
4. **知识库论据**：引用 `/kb` 条目 **ID**（如 KB-007 私有化交付范围、KB-008 数据不出境）
5. **红线检查**：sales-playbook 红线摘要逐条核对（不承诺准确率/不贬损竞品/不透露客户名单）

**中间结论**：带理由卡的推荐清单 + 下一步切入动作（关联 CRM 未闭环跟进）。

## 第 4 段：经营节奏

触发器表（任一触发即建议建日历/卡片）：

| 触发器 | 来源 | 动作 |
|---|---|---|
| renew ≤ 90 天 | R-RENEW | 续约沟通会 + 价值证明材料 |
| renew 91–180 天 | R-RENEW-PLAN | 续约准备盘点 |
| 试用到期 | crm tags 试用 | 转化跟进 |
| NPS 回访 | R-NPS / nps ≤ 6 | 根因回访 |
| 未闭环 follow_up | timeline.open_follow_ups | 兑现承诺 |

落地为协作工具待办：

```bash
cgpool calendar create "<公司>续约沟通" --at <ISO时间> \
  --kind agent_task --assignee <humanId> --prompt "复盘 KH2025xxx /health 与 timeline，准备续约话术"
cgpool card add <boardId> "<公司>跟进：<事项>" --column <colId> --assign <humanId> \
  --description "第 2/3 段要点与下一步动作"
```

（确切参数以 `cgpool help` 为准；创建失败如实报告，不得谎称已建。）

**中间结论**：节奏建议 + 已创建的日历/卡片 ID（或失败说明）。

## 第 5 段：合规产出

报告、话术、邮件——凡可能发给客户/对外的文本，落盘后必须运行：

```bash
python3 scripts/compliance_check.py <落盘文件>
```

- exit 1（存在高风险/中风险）：逐条修复（改写表述/补来源标注）→ 重跑至 exit 0
- 关键数字必须带来源标注（`（来源：/customers/KH2025031/health）`、`（来源：/quote）` 等）
- 违规词库为演示口径；发现词库未覆盖的可疑表述同样要改写并在交付说明中标注

合规通过后，按 `references/report-template.md` 生成六节 Markdown 报告落盘：
客户概况 / 体检 / 风险与缺口 / 方案切入 / 经营节奏 / 下一步。
每次输出必须包含四件套：**关键假设 / 数据缺口 / 风险提示 / 免责声明**（含「示例-」虚构声明）。

人工复核流转（发送前硬门槛）：

```bash
cgpool card add <boardId> "【待复核】<客户>经营报告 → <目标客户/渠道>" --column <colId> \
  --assign <humanId> --description "合规检查已过（exit 0）；请人工复核后放行"
```

- 文件头标注：`> 复核状态：待人工复核`；未经复核的内容不得标记为"已发送"
- 顾问驳回 → 修改 → 重跑合规 → 重新提卡

**中间结论**：合规检查结果（命中数）+ 报告路径 + 待复核卡片 ID。

## Non-negotiables（硬性约束）

1. **虚构声明**：demo 客户、案例、价目、资质条目全部「示例-」前缀 + disclaimer；禁止输入真实客户个人信息做外部演示。
2. **服务不可达即停**：`MOCK_SERVICE_UNREACHABLE`（exit 2）→ 停段说明，不编造金额/案例/条款。
3. **数字唯一来源**：报价、使用率、合同额一律来自 API 或 scripts 计算，禁止心算；引用注明来源（`（来源：/customers/KH2025031/health）`）。
4. **对外文本硬门槛**：`compliance_check.py` exit 0 + 人工复核卡放行，才可标记为可发送；禁承诺交付质量（翻译准确率/出版级）/禁贬损竞品/禁未经授权披露客户名单。
5. **隐私**：真实接入先脱敏（联系人/手机号/合同号），不写日志、不出网（egress 白名单内）。
6. **边界声明**：不替代法务（合同）、商务（报价确认）、持牌资质举证（投标）。

## 文件导航

| 文件 | 何时用 |
|---|---|
| `scripts/fetch.sh` | 第 0/1/2 段调 customer_mock |
| `scripts/products.sh` | 第 3 段调 product_mock |
| `scripts/crm.sh` | 第 0 段调 crm_mock 沟通记录 |
| `scripts/compliance_check.py` | 第 5 段对外文本合规扫描 |
| `references/field-dictionary.md` | mock 字段 ↔ 销售口径映射（household_id ≡ customer_id） |
| `references/sales-playbook.md` | 行业×场景切入表/触发器/红线摘要 |
| `references/report-template.md` | 画像卡与六节报告模板 |
