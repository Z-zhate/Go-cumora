# pr-crisis-response — 危机应对与声明成稿

公关小组的**口径面**：定性（该不该回应）→ 分级 → 暂存声明 → 完整声明 → 交言謹复核 → 人工放行 → 分发。

与 `pr-opinion-monitor` 共用同一套四级分级（S1 重大危机 / S2 高危 / S3 关注 / S4 观察）；
事实从舆情监测取，本技能不改写事实。

## 文件

| 文件 | 说明 |
|---|---|
| `SKILL.md` | 6 段工作流（事实确认 → 分级与是否回应 → 黄金 1 小时 → 完整声明 → 交言謹复核 → 交付 → 可选分发） |
| `scripts/compliance_check.py` | 对外文本合规扫描，两个口径：`--profile crisis` / `--profile ad` |
| `references/crisis-classification.md` | 是否回应的判定树、响应时效（1h/4h/24h）、跨市场差异 |
| `references/holding-statement.md` | 暂存声明六段模板、禁语表、法务审核硬门禁 |
| `references/scct-templates.md` | SCCT 五策略（否认/淡化/重建/加强/回避）+ 每种的中文声明骨架 |
| `references/golden-hour.md` | 0–60 分钟时间表、Noise/Issue/Crisis 三档判据 |
| `references/message-house.md` | 关键信息屋、记者 Q&A 姿态矩阵、内部信、T+0→T+30d 时间线 |
| `references/review-cases.md` | 复盘框架（复盘处置结构，不是抄措辞） |

## 合规检查脚本

```bash
cd /workspace/skills/pr-crisis-response
python3 scripts/compliance_check.py --profile crisis /tmp/statement.md
python3 scripts/compliance_check.py --profile ad     /tmp/ad.md
cat draft.md | python3 scripts/compliance_check.py - --profile crisis
python3 scripts/compliance_check.py --profile crisis /tmp/a.md --json
```

- `--profile` 默认 `crisis`。
- `crisis` 词库：结果承诺、越权承诺、绝对化、未授权披露、不确定利益确定化、
  情绪化归因、责任外推、空泛安抚，以及缺少来源的关键数字。
- `ad` 词库（广告法）：一级禁用词（`第一/最佳/顶级/神器/黑科技/爆款/国家级/世界级` 等，直接建议替换）、
  二级需人工确认（`100%/零风险/无副作用/永久`），命中行业词（保健/保险/教育/房产/医美/理财/投资/药品/医疗）
  追加免责声明提醒。
- 退出码：`0` 无高风险中风险 / `1` 存在需修改项 / `2` 用法或文件错误。

> 脚本是**辅助筛查**（演示词库），通过不等于可发布：**言謹复核**与复核卡放行不可省。

## 合规硬门禁

任何声明在**同时**满足以下两条前不得对外，也不得进入分发段：

1. **言謹判定「通过」**（红线/黄线必须先清）；言謹在 `../pr-compliance-review/`，
   用自己技能里更严的公关对外口径词库（`--profile pr`）复核，并把红线/黄线直接指出来；
2. 复核卡经负责人**人工放行**。

本地预检（`--profile crisis`）只是减少与言謹往返的第一步，不构成放行条件。

## 时间窗口

| 级别 | 内部通报 | 暂存声明 | 完整声明 |
|---|---|---|---|
| S1 重大危机 | 1 小时内 | 4 小时内 | 24 小时内 |
| S2 高危 | 尽快 | 24 小时内定口径 | 视核查进度 |

档位（Noise / Issue / Crisis）与 SCCT 策略的选定见 `references/golden-hour.md` 与
`references/scct-templates.md`。

## 使用

```bash
# 1) 取事实（在舆情监测技能里）
cd /workspace/skills/pr-opinion-monitor
bash scripts/yy.sh GET "/monitoring/data/61367"
bash scripts/yy.sh GET "/monitoring/data/61367/comments?page=1&size=20"

# 2) 本地预检 + 成稿（在本技能里）
cd /workspace/skills/pr-crisis-response
python3 scripts/compliance_check.py --profile crisis /tmp/statement.md

# 3) 交言謹复核（必须；未通过不得对外）
cgpool card add <boardId> "【合规复核】关于<事件>的声明" --column <colId> --assign yanjin \
  --description "S<x>；SCCT 策略=<策略>；请按公关对外口径复核后放行"

# 4) 交付
cgpool doc create "关于<事件>的声明（草稿 v1）" --body "<全文>"
cgpool dm <负责人 id> "声明已出稿，全文在文档里，请你确认后我再发。"
```

宣传与老板发言（非危机场景）走 `../pr-brand-copy/`；该技能复用本脚本的 `--profile ad`。
