# 字段字典：mock 字段 ↔ 销售口径映射

三个 mock 服务的字段中文名与销售口径对照。**所有数字引用必须标注来源端点**。

> ⚠️ crm_mock 的 `household_id` 字段在新译数据集中语义 ≡ customer_mock 的
> `customer_id`（值同为 `KH2025xxx`）。这是结构体零改动复用的结果，检索沟通记录时
> 用 `household_id=<customer_id>`。crm 的 `member_name` 语义 = 联系人姓名；
> `id_card` 在新译数据集恒为空。

## customer_mock（:8894，`fetch.sh`）

| 字段 | 中文名 | 销售口径 | 备注 |
|---|---|---|---|
| customer_id | 客户编号 | 客户主键（KH2025xxx） | `/lookup` 返回 |
| company | 客户名称 | 公司抬头 | 均「示例-」虚构 |
| industry / scale / region | 行业 / 规模 / 区域 | 客户分层维度 | 行业∈出版传媒/央企信息中心/航天院所/跨境贸易/高校/政务/智能制造 |
| deployment | 部署形态 | 公有云/私有化/国产化 | 切私有化方案时核对 |
| languages | 语种需求 | 已购服务语种对 | |
| products_owned[].sku | 已购 SKU | 产品矩阵 ID | 与 product_mock 的 id 同一命名空间 |
| products_owned[].since / annual_value / status | 启用时间 / 年值 / 状态 | 在框金额与状态 | 来源：`/customers/{id}` |
| contacts[].name / role / phone_tail / preference | 联系人 / 角色 / 手机尾号 / 渠道偏好 | 沟通入口 | 尾号是 `/lookup` 检索键 |
| contract.renew_date | 续约日 | 年框到期日 | 缺失 → /health 产出 D-RENEW |
| contract.annual_value | 年框金额 | 合同额 | |
| contract.usage_pct | 合同用量占比 | 用量健康度 | null=档案缺失（≠0）；<40 high、40–59 medium（来源：`/customers/{id}/health`） |
| contract.nps | 净推荐值 | 关系温度 | ≤6 贬损区间（来源：`/customers/{id}/health`） |
| health_flags[] | 风险标记 | 竞争/组织信号 | 原字段透传，不改写 |
| goals[] | 年度目标 | 扩购切入点 | |

### /health 产出（机械规则，来源：`/customers/{id}/health`）

| ID | 含义 | severity |
|---|---|---|
| R-RENEW | 续约日 ≤90 天 | high |
| R-RENEW-PLAN | 续约日 91–180 天 | medium |
| R-USAGE | 用量 <40 / 40–59 | high / medium |
| R-NPS | NPS ≤6 | high |
| R-FLAG-\<i\> | health_flags[i] 非空 | medium |
| D-RENEW / D-USAGE / D-NPS | 续约日/用量/NPS 缺失 | data_gap |

`evidence` 字段含服务端原始数值（如 `days_until_renew`）——引用天数用它，禁止心算。

## product_mock（:8895，`products.sh`）

| 字段 | 中文名 | 销售口径 |
|---|---|---|
| id | SKU 编号 | HW-硬件 / AG-智能体 / MD-内容决策 / OP-平台 / PO-插件 |
| category | 品类 | api / sdk / 插件 / 智能体 / 硬件 / 内容决策 |
| delivery | 交付形态 | 公有云/私有化/国产化/端侧 |
| languages | 语种覆盖 | 能力边界话术依据 |
| price_model / price_band | 计费模式 / 价格带 | 区间话术依据；**报价确认归商务** |
| dependencies | 依赖 | 实施可行性核对 |
| cases[].case_id / outcome | 案例 / 成果 | 推荐理由卡论据（「示例-」虚构） |
| kb[].id / type / body | 知识条目 / 类型（资质/SLA/交付边界/条款）/ 正文 | 标书应答与承诺边界依据 |

## crm_mock（:8893，`crm.sh`；新译数据集 `-fixtures ./fixtures-newtranx`）

| 字段 | 中文名 | 销售口径 | 备注 |
|---|---|---|---|
| household_id | **客户 ID** | ≡ customer_id（KH2025xxx） | ⚠️ 字段名历史遗留 |
| member_name | 联系人姓名 | 对接人 | |
| channel / direction | 渠道 / 方向 | 沟通方式 | 微信/电话/面谈/邮件 |
| occurred_at | 发生时间 | 跟进时间轴 | |
| topic / summary | 主题 / 摘要 | 沟通内容 | q 检索覆盖 |
| recommendations_made[].product_id | 已推荐产品 | 推进中的商机 | 引用 product_mock SKU |
| customer_mentions（需求/预算/部署/竞品/续约/组织） | 客户提及要点 | 商机信号 | 销售口径键 |
| follow_up.promised_at / note | 承诺时间 / 事项 | 未闭环跟进 | timeline.open_follow_ups |
| tags | 标签 | 线索来源（展会等） | C7 演示用 |
| timeline.total / open_follow_ups | 沟通次数 / 未闭环清单 | 客户活跃度 | 来源：`/customers/{id}/timeline` |
