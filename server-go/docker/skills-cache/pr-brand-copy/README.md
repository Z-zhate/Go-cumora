# pr-brand-copy — 宣传与高管发言

公关三技能组的**传播面**：通稿、老板/高管发言、内部信、媒体 Q&A、社媒文案、整合营销。
不做危机应对（那走 `pr-crisis-response`），不做舆情采集（那走 `pr-opinion-watch`）。

## 文件

| 文件 | 说明 |
|---|---|
| `SKILL.md` | 5 段工作流（定调与场景 → 素材核对 → 成稿 → 合规 → 交付与复核） |
| `references/boss-speech.md` | 老板/高管 6 类发言（90 字止血声明 / 完整声明 / 媒体 Q&A / 内部信 / 朋友圈）、10 条禁语、72 小时行动清单 |
| `references/press-release.md` | 12 类通稿场景、导语与引语规则、4 种媒体适配、记者 pitch 模板 |
| `references/agency-workflow.md` | 六岗位产出与责任边界、阶段人工确认门禁、一页 brief 模板 |

## 合规检查（复用危机技能的脚本，广告法口径）

```bash
cd /workspace/skills/pr-brand-copy
python3 ../pr-crisis-response/scripts/compliance_check.py --profile ad /tmp/copy.md
```

退出码 `0` 无高风险中风险 / `1` 存在需修改项 / `2` 用法或文件错误。
一级禁用词必须替换；二级需确认真实性；命中行业词要补免责声明。

> 通过不等于可发布：**人工确认是硬门禁**。

## 门禁

- **整合营销**：Brief → 策略 → 创意 → 文案 → 设计 → 定稿 → 分发，
  **每阶段未获人工确认不进下一阶段**。
- **对外稿件**：广告法口径复核退出码 0 **且** 复核卡人工确认，两条齐备才发。

## 素材纪律

数字与事实只有两个来源：**舆情记录**（带编号、原句逐字）或**用户提供的一手材料**。
凑不到出处的数字**删除**，不改成"大幅""显著"这类模糊说法。
涉及客户/合作方名称未经书面授权一律脱敏。

## 使用

```bash
cd /workspace/skills/pr-opinion-watch
bash scripts/pr.sh GET "/api/opinions/op-20261008-005"     # 取素材

cd /workspace/skills/pr-brand-copy
python3 ../pr-crisis-response/scripts/compliance_check.py --profile ad /tmp/copy.md
cgpool doc create "<标题>（草稿 v1）" --body "<全文>"
cgpool card add <boardId> "【待确认】<标题>" --column <colId> --assign <负责人 id> \
  --description "广告法口径复核已通过；待人工确认后对外"
cgpool dm <负责人 id> "稿子定了，摘要：<3 句以内>。全文在文档里，你确认后我就发。"
```
