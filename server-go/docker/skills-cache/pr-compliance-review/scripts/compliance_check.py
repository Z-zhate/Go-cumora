#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""对外文本合规检查器：三个 profile。

  pr      公关对外文本口径 —— 承诺性表述、未经复核的对外口径、
          披露客户/数据出境细节、贬损竞品、未标注来源的数字（默认档）
  crisis  危机/声明口径 —— 结果承诺、越权承诺、绝对化、未授权披露、
          不确定利益确定化、情绪化归因、责任外推、空泛安抚
  ad      广告法口径 —— 一级/二级禁用词分级 + 行业词免责声明提醒

用法:
  python3 compliance_check.py <file> [file ...] [--profile pr|crisis|ad] [--json]
  cat draft.md | python3 compliance_check.py - --profile pr

退出码: 0=无高风险/中风险发现; 1=存在需修改项; 2=用法或文件错误。

词库为演示口径，真实业务需按监管与公司合规规定扩充；
本工具是**辅助筛查**，不替代人工复核。
"""

import argparse
import json
import re
import sys

PROFILES = ("pr", "crisis", "ad")

# ---------------------------------------------------------------- pr
# 公关对外文本口径。与 crisis 档的区别：crisis 针对"事件声明"，本档针对
# "日常对外文本"（通稿、宣传、发言人答复、社媒文案），因此额外覆盖
# 未经复核的对外口径、客户/数据出境披露、贬损竞品这三类。
PR_RULES = [
    (r"保证|确保|一定(会|能|做到)|承诺(一定|绝不)|绝不会",
     "high", "承诺性表述",
     "对结果的确定性承诺不可兑现且可诉；改为说明已采取的措施与可核查的时间表"),
    (r"已(经)?(确认|核实|证实)无误|口径已定|可以对外(说|讲|发)",
     "high", "未经复核的对外口径",
     "在合规复核与人工放行前宣称口径已定，等于绕过门禁；改为「待复核后统一口径」"),
    (r"内部(决定|定了|已经)|领导(已)?(同意|批准)|已经过领导",
     "high", "未经复核的对外口径",
     "以「内部已定/领导已同意」替代复核卡会绕过门禁，出事时无人能证明口径来源；走流程并留痕"),
    (r"客户(名单|名称|包括|有[:：]?)|在用客户包括|我们的客户有|服务了\s*[A-Za-z\u4e00-\u9fff]{2,}\s*(公司|集团|银行)|合作(伙伴|客户)(包括|有)",
     "high", "披露客户细节",
     "未经客户书面授权披露其名称/名单违反保密义务；用脱敏后的行业或规模描述替代"),
    (r"数据出境|跨境传输|传输至境外",
     "high", "数据出境细节披露",
     "对外文本披露数据出境安排会招致监管与舆论双重追问；由法务确认可披露口径后再写"),
    (r"存储在?(海外|境外|国外)|(海外|境外|国外)服务器|服务器[^。，]{0,6}(海外|境外|国外)|在(新加坡|香港|美国|日本|欧洲)[^。，]{0,6}服务器",
     "medium", "数据出境细节披露",
     "提及数据存储在境外会引来合规追问；除非法务已确认可披露，否则改成中性的「按适用的数据管理要求存储」"),
    (r"竞品|竞争对手|友商.{0,8}(不如|差|抄|模仿)|某(公司|平台)的(做法|问题).{0,6}(可耻|可笑)",
     "high", "贬损竞品",
     "贬损同行构成商业诋毁风险；改为只陈述己方可举证的事实与差异"),
    (r"最好的|最强的|唯一的|第一(家|个)?|行业领先|国内首创|史上首次",
     "medium", "绝对化用语",
     "绝对化表述难以举证且违反广告法口径；改为可佐证的客观描述或具体指标"),
    (r"零风险|无风险|百分百|100%|永久(免费|有效)|包治|绝对安全",
     "medium", "效果绝对化",
     "效果类绝对化表述需人工确认真实性并有据可查；无依据时删除或改为区间描述"),
    (r"敬请放心|请大家放心|不会有任何影响|完全没问题",
     "medium", "空泛安抚",
     "无依据的安抚等价于承诺；改为说明具体核查范围与结论"),
    (r"恶意|别有用心|不排除(竞争对手|有人)所为|故意抹黑",
     "medium", "情绪化归因",
     "在无证据且未进入法律程序时指控对方动机会激化对立；改为只陈述事实与已取证情况"),
]

# 关键数字（金额/比例/年限/条数）建议标注来源。`pr` 档比 `crisis` 更严：
# 只认显式的来源标注（"来源：" / 记录编号 / 报告名），不认端点路径。
PR_SOURCE = re.compile(r"（来源：|\(来源：|来源[:：]|数据来源|据.{0,12}(报告|统计|数据)|编号[:：]|id[:：]?\s*\d", re.I)

# ---------------------------------------------------------------- crisis

# (正则, 严重度, 类别, 说明)
CRISIS_RULES = [
    (r"保证|确保|一定(会|能|做到)|彻底解决|绝不(会|再)?",
     "high", "结果承诺",
     "对结果作确定性承诺不可兑现、且可诉；改为说明已采取的措施与可核查的时间表"),
    (r"已彻底整改|绝无此事|零风险|不存在任何问题",
     "high", "越权承诺",
     "在没有第三方或监管确认前宣称已彻底整改/绝无此事，一旦被证伪会显著加重信任损失；改为陈述已完成的动作与复核安排"),
    (r"客户名单|在用客户包括|我们的客户有",
     "high", "未授权披露",
     "未经客户书面授权披露其名称/名单涉嫌违反保密义务；用脱敏后的行业或规模描述替代"),
    (r"最(好|强|优|全|大|低)|第[一二三]|唯一|史上",
     "medium", "绝对化用语",
     "绝对化表述违反广告法口径且难以举证；改为可佐证的客观描述或具体指标"),
    (r"内部有人|关系户|已经打过招呼",
     "medium", "不确定利益确定化",
     "把不确定的关系/审批说成确定，误导公众且可能被解读为不当影响"),
    (r"恶意造谣|别有用心|不排除竞争对手",
     "medium", "情绪化归因",
     "在无证据且未进入法律程序时指控对方动机，会激化对立；改为只陈述事实与已取证情况"),
    (r"员工个人行为|系统故障导致|是外包做的",
     "medium", "责任外推",
     "急于切割责任会被读作推诿；先承认关切与己方管理责任，再说明具体原因"),
    (r"敬请放心|请大家放心|不会影响用户",
     "medium", "空泛安抚",
     "无依据的安抚等价于承诺；改为说明具体核查范围与结论"),
]

# ---------------------------------------------------------------- ad

AD_RULES = [
    (r"第一|最佳|顶级|顶尖|神器|黑科技|爆款|国家级|世界级|独家首发|销量冠军",
     "high", "广告法一级禁用",
     "广告法明令禁止的绝对化/排他性用语；改为可证的具体参数或第三方评测结论"),
    (r"100%|百分百|零风险|无副作用|永久|永不|包治",
     "medium", "广告法二级需确认",
     "效果类绝对化表述，需人工确认真实性并有据可查；无依据时删除或改为区间描述"),
]

# 行业词 → 追加免责声明提醒
AD_INDUSTRY = re.compile(r"保健|保险|教育|房产|医美|理财|投资|药品|医疗")

# 关键数字（金额/比例/年限）
NUM = re.compile(r"\d[\d,，.]*\s*(万|亿元|元|%|％|倍|条|篇|人)")

# crisis 档的免检来源：端点 / 脚本名 / 来源标注
SOURCE = re.compile(r"（来源：|\(来源：|/api/|/customers|/products|/cases|/kb|scripts/", re.I)

RULES = {"pr": PR_RULES, "crisis": CRISIS_RULES, "ad": AD_RULES}

# 专有名词白名单：这些名字里含有会被规则误命中的字（「中国第一历史档案馆」里的
# 「第一」、「第一财经」里的「第一」）。扫描前先把它们从行内去掉，
# 否则本租户的实际文本（到处都有「第一历史档案馆」）会淹没在误报里。
PROPER_NOUNS = re.compile(
    r"中国第一历史档案馆|第一历史档案馆|第一财经|第一汽车|第一医院|第一附属医院|"
    r"第一中学|第一小学|第一人民医院|天下第一泉|第一太平戴维斯"
)


def _strip_proper_nouns(line):
    return PROPER_NOUNS.sub("口口口口口口", line)


def scan_line(line, profile):
    """Return a list of findings for one line under the given profile."""
    # Proper nouns are masked first so their internal characters can't trip a
    # rule; the original text is still reported in `line`.
    masked = _strip_proper_nouns(line)
    findings = []
    for pat, sev, cat, note in RULES[profile]:
        m = re.search(pat, masked)
        if m:
            findings.append({
                "severity": sev, "category": cat, "profile": profile,
                "match": m.group(0), "line": line.strip()[:120],
                "suggestion": note,
            })
    if profile == "ad" and AD_INDUSTRY.search(line):
        findings.append({
            "severity": "low", "category": "行业免责声明",
            "profile": profile, "match": AD_INDUSTRY.search(line).group(0),
            "line": line.strip()[:120],
            "suggestion": "涉敏感行业，须补齐法定免责声明与风险提示（需人工确认适用条款）",
        })
    if profile in ("crisis", "pr") and NUM.search(line):
        src = PR_SOURCE if profile == "pr" else SOURCE
        if not src.search(line):
            for nm in NUM.finditer(line):
                findings.append({
                    "severity": "low", "category": "数据缺来源",
                    "profile": profile, "match": nm.group(0),
                    "line": line.strip()[:120],
                    "suggestion": "关键数字缺少可核查来源；补来源标注（记录编号/报告名）或删除该数字",
                })
    return findings


def scan_text(text, source, profile):
    findings = []
    for i, line in enumerate(text.splitlines(), 1):
        stripped = line.strip()
        if not stripped:
            continue
        # 短标题行只查禁语，不做数字来源检查
        if stripped.startswith("#") and len(stripped) < 60:
            masked = _strip_proper_nouns(stripped)
            for pat, sev, cat, note in RULES[profile]:
                m = re.search(pat, masked)
                if m:
                    findings.append({
                        "severity": sev, "category": cat, "profile": profile,
                        "match": m.group(0), "line": f"L{i} {stripped[:110]}",
                        "suggestion": note, "source": source,
                    })
            continue
        for f in scan_line(line, profile):
            f["line"] = f"L{i} {f['line']}"
            f["source"] = source
            findings.append(f)
    return findings


TITLES = {
    "pr": "合规检查（公关对外文本口径）",
    "crisis": "合规检查（危机/声明口径）",
    "ad": "合规检查（广告法口径）",
}


def main():
    ap = argparse.ArgumentParser(description="对外文本合规检查器（pr / crisis / ad 三个口径）")
    ap.add_argument("files", nargs="+", help="待检查的文本文件，- 表示 stdin")
    ap.add_argument("--profile", choices=PROFILES, default="pr",
                    help="词库口径：pr=公关对外文本（默认），crisis=危机/声明，ad=广告法")
    ap.add_argument("--json", action="store_true", help="输出 JSON")
    args = ap.parse_args()

    findings = []
    for path in args.files:
        if path == "-":
            findings.extend(scan_text(sys.stdin.read(), "<stdin>", args.profile))
            continue
        try:
            with open(path, encoding="utf-8") as f:
                findings.extend(scan_text(f.read(), path, args.profile))
        except OSError as e:
            print(f"cannot read {path}: {e}", file=sys.stderr)
            return 2

    high = [f for f in findings if f["severity"] == "high"]
    medium = [f for f in findings if f["severity"] == "medium"]
    low = [f for f in findings if f["severity"] == "low"]

    if args.json:
        print(json.dumps({
            "profile": args.profile,
            "high": len(high), "medium": len(medium), "low": len(low),
            "verdict": "红线" if high else ("黄线" if medium else "通过"),
            "findings": findings,
        }, ensure_ascii=False, indent=2))
    else:
        out = ["=" * 66, TITLES[args.profile] + f"（profile={args.profile}）", "=" * 66]
        if not findings:
            out.append("未发现违规表述；关键数字来源标注完整。")
        for sev, items in (("HIGH", high), ("MEDIUM", medium), ("LOW", low)):
            for f in items:
                mark = {"HIGH": "[高]", "MEDIUM": "[中]", "LOW": "[低]"}[sev]
                out.append(f"{mark} [{f['category']}] {f['source']} {f['line']}")
                out.append(f"      命中: 「{f['match']}」 — {f['suggestion']}")
        out.append("-" * 66)
        out.append(f"汇总: 高风险 {len(high)} / 中风险 {len(medium)} / 建议 {len(low)}")
        if high:
            out.append("结论: 红线 —— 高风险项必须先清零，不得对外。")
        elif medium:
            out.append("结论: 黄线 —— 按建议改写后重跑，改完仍需人工复核。")
        else:
            out.append("结论: 通过（机器筛查）—— 仍需人工复核，机器词库覆盖不到事实真伪与法域差异。")
        print("\n".join(out))

    return 1 if (high or medium) else 0


if __name__ == "__main__":
    sys.exit(main())
