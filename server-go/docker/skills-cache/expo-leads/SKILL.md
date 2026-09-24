---
name: expo-leads
description: 新译科技展会线索助手（mock 数据通路版）。当用户提出名片/口述线索录入、展会跟进、
  线索查重、建档挂靠、24 小时跟进卡、跟进邮件草稿类请求时使用。查重必须走 /lookup 与 /leads，
  禁止静默建档；邮件发送前必须过合规检查。
---

# 展会线索助手（NewTranx Mock 数据通路版）

现场线索结构化 → 查重 → 建档或挂靠 → 跟进卡与邮件草稿 → 合规复核。
数据来自 `customer_mock`（:8894）的 `/lookup` 与 `/leads`。

> **服务不可达时明确报错（MOCK_SERVICE_UNREACHABLE），绝不编造客户档案。**
> demo 一律用 fixtures 中的虚构公司与联系人（「示例-」/虚构姓名）。

## 工作流总览（5 段，严格按序，每段给中间结论）

```
第 0 段   录入结构化  → 名片/口述 → company/person/场景/意向 SKU/紧急度
第 1 段   查重        → fetch.sh /lookup?contact= + /leads
第 2 段   建档/挂靠   → 命中挂靠既有客户；未中且信息缺 → data_gaps 待确认清单
第 3 段   跟进动作    → 24h 跟进卡 + 3 天内跟进邮件草稿
第 4 段   合规复核    → 邮件过 compliance_check.py → 人工复核卡
```

## 第 0 段：录入结构化

把名片照片/口述整理成五字段结构（缺失字段标「待补」）：

| 字段 | 说明 |
|---|---|
| company | 公司名称（口述听不清标「待补」） |
| person | 姓名/职务/联系方式（尾号或完整号） |
| 场景 | 会议翻译/文档出版/情报/采集… |
| 意向 SKU | 如 HW-ME-001、AG-TR-001（可对照 products.sh 检索确认） |
| 紧急度 | 高（明确预算/时间点）/ 中 / 低 |

**中间结论**：结构化线索卡 + 待补字段清单。

## 第 1 段：查重

```bash
bash scripts/fetch.sh "/lookup?contact=<手机尾号或姓名>"   # 既有客户命中？
bash scripts/fetch.sh "/leads"                              # 线索池查重（公司名人工比对）
```

- `/lookup` 命中 → 该联系人属于既有客户（记 customer_id），走挂靠
- `/leads` 中公司名相同/相近 → 已有线索（记 lead_id），合并处理不重复建
- 均未命中 → 新线索

**中间结论**：查重结论（命中 customer_id / lead_id / 新线索）。

## 第 2 段：建档或挂靠

- **挂靠**：既有客户 → 在该客户档案语境下继续（建议接 account-advisor 第 0 段拉全档案）
- **新建**：新线索且五字段齐 → 建 lead 草稿（demo 中 fixtures 为只读，产出落盘 `/tmp/` 或 CRM 工单）
- **不静默建档**：未命中且关键字段缺（company/场景/联系方式任一缺）→ 产出「待确认清单」
  交现场同事补齐，**禁止凭猜测建档**

**中间结论**：建档/挂靠/待确认 三选一结论。

## 第 3 段：跟进动作

24 小时跟进卡：

```bash
cgpool card add <boardId> "【24h 跟进】<公司> <人>（<展会名>）" --column <colId> \
  --assign <ownerId> --description "场景/意向 SKU/紧急度 + 查重结论"
```

3 天内跟进邮件草稿（落盘）：开场提展会交流点 → 对应场景一句话价值（引意向 SKU 与
`/cases` 案例可选用）→ 明确下一步（试用/方案/到访）→ 签名。
（确切 cgpool 参数以 `cgpool help` 为准；创建失败如实报告。）

**中间结论**：卡片 ID + 邮件草稿路径。

## 第 4 段：合规复核

```bash
python3 scripts/compliance_check.py <邮件草稿>
```

exit 1 → 改写重跑至 exit 0 → 人工复核卡（发送前硬门槛）。

**中间结论**：合规命中数 + 复核卡 ID。

## Non-negotiables（硬性约束）

1. **虚构声明**：demo 名片/线索均为虚构（「示例-」前缀）；**真实名片信息先脱敏再进流程**，不写日志、不出网。
2. **服务不可达即停**：`MOCK_SERVICE_UNREACHABLE`（exit 2）→ 停段说明，不编造。
3. **不静默建档**：查重未中且信息缺 → 待确认清单，禁止猜填。
4. **对外文本硬门槛**：邮件必须 compliance_check.py exit 0 + 人工复核卡放行。
5. **数字唯一来源**：SKU/案例引用一律来自 API（products.sh / fetch.sh），注明来源。
6. **边界声明**：不替代销售负责人对线索真实性的判断与商务承诺。

## 文件导航

| 文件 | 何时用 |
|---|---|
| `scripts/fetch.sh` | 第 1 段查重（/lookup、/leads） |
| `scripts/compliance_check.py` | 第 4 段邮件合规扫描 |
