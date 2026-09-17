#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
家庭财务健康打分（8 项指标，满分 100）

用法:
  python3 financial_health.py --emergency-months 4 --saving-rate 0.18 \
      --debt-ratio 0.45 --mortgage-to-networth 0.6 \
      --coverage-multiple 6 --premium-ratio 0.06 \
      --allocation-match 0.6 --income-stability 0.5
"""

import argparse
import sys


def score(v, healthy, warn, reverse=False, higher_better=True):
    """三档打分：健康满分 / 警戒 0.6 / 危险 0.2"""
    pass


def grade(v, lo, hi, reverse=False):
    """
    lo/hi 为健康区间（含）；warn 区间给 0.6；其余 0.2
    reverse=True 表示越小越好（如负债率）
    """
    if lo <= v <= hi:
        return 1.0, "健康"
    if reverse:
        if v <= hi * 1.6:
            return 0.6, "警戒"
        return 0.2, "危险"
    else:
        if v >= lo * 0.5:
            return 0.6, "警戒"
        return 0.2, "危险"


def main():
    p = argparse.ArgumentParser(description="家庭财务健康打分")
    p.add_argument("--emergency-months", type=float, required=True, help="应急金覆盖月数")
    p.add_argument("--saving-rate", type=float, required=True, help="储蓄率(小数, 如0.25)")
    p.add_argument("--debt-ratio", type=float, required=True, help="月还款/月可支配收入(小数)")
    p.add_argument("--mortgage-to-networth", type=float, required=True, help="房贷/净资产(小数)")
    p.add_argument("--coverage-multiple", type=float, required=True, help="总保额/年支出倍数")
    p.add_argument("--premium-ratio", type=float, required=True, help="年保费/年收入(小数)")
    p.add_argument("--allocation-match", type=float, required=True, help="投资配置与年龄匹配度 0-1")
    p.add_argument("--income-stability", type=float, required=True, help="收入稳定度 0-1")
    args = p.parse_args()

    items = []

    # 1 应急金 15
    r, g = grade(args.emergency_months, 6, 999)
    items.append(("应急金覆盖月数", f"{args.emergency_months:g} 个月", "≥6", g, r, 15))
    # 2 储蓄率 15
    r, g = grade(args.saving_rate, 0.30, 1.0)
    items.append(("储蓄率", f"{args.saving_rate*100:.0f}%", "≥30%", g, r, 15))
    # 3 负债刚性 15（越小越好）
    r, g = grade(args.debt_ratio, 0, 0.30, reverse=True)
    items.append(("负债刚性系数", f"{args.debt_ratio*100:.0f}%", "≤30%", g, r, 15))
    # 4 房贷占净资产 10
    r, g = grade(args.mortgage_to_networth, 0, 0.40, reverse=True)
    items.append(("房贷占净资产比", f"{args.mortgage_to_networth*100:.0f}%", "≤40%", g, r, 10))
    # 5 保障充足度 15
    r, g = grade(args.coverage_multiple, 10, 999)
    items.append(("保障充足度", f"{args.coverage_multiple:g} 倍", "≥10倍", g, r, 15))
    # 6 保费负担率 10（区间型：5%-10% 满分，10-15% 或 <5% 降档）
    pr = args.premium_ratio
    if 0.05 <= pr <= 0.10:
        r, g = 1.0, "健康"
    elif 0.10 < pr <= 0.15 or 0 < pr < 0.05:
        r, g = 0.6, "警戒"
    else:
        r, g = 0.2, "危险"
    items.append(("保费负担率", f"{pr*100:.1f}%", "5%–10%", g, r, 10))
    # 7 配置匹配 10
    r, g = grade(args.allocation_match, 0.8, 1.0)
    items.append(("投资配置匹配度", f"{args.allocation_match*100:.0f}%", "匹配", g, r, 10))
    # 8 收入稳定 10
    r, g = grade(args.income_stability, 0.8, 1.0)
    items.append(("现金流稳定性", f"{args.income_stability*100:.0f}%", "多源/稳定", g, r, 10))

    total = sum(w * r for _, _, _, _, r, w in items)

    if total >= 85:
        level = "🟢 稳健"
    elif total >= 70:
        level = "🟡 基本健康"
    elif total >= 55:
        level = "🟠 需调整"
    else:
        level = "🔴 高风险"

    out = []
    out.append("=" * 66)
    out.append("家庭财务健康体检")
    out.append("=" * 66)
    out.append(f"{'指标':<16}{'实测':>10}{'健康值':>10}{'评级':>8}{'得分':>10}")
    out.append("-" * 66)
    for name, val, std, g, r, w in items:
        mark = {"健康": "🟢", "警戒": "🟡", "危险": "🔴"}[g]
        out.append(f"{name:<16}{val:>10}{std:>10}{mark+g:>8}{w*r:>7.1f}/{w}")
    out.append("-" * 66)
    out.append(f"{'总分':<16}{'':>10}{'':>10}{'':>8}{total:>7.1f}/100")
    out.append(f"{'评级':<16}{level}")
    out.append("")

    weak = [(n, v, s, g) for n, v, s, g, r, w in items if g == "危险"]
    warn = [(n, v, s, g) for n, v, s, g, r, w in items if g == "警戒"]
    if weak:
        out.append("【🔴 优先处理】")
        for n, v, s, g in weak:
            out.append(f"  · {n}：实测 {v}，健康标准 {s}")
    if warn:
        out.append("【🟡 关注改善】")
        for n, v, s, g in warn:
            out.append(f"  · {n}：实测 {v}，健康标准 {s}")
    if not weak and not warn:
        out.append("各项均在健康区间，保持即可。")
    out.append("")
    out.append("注：打分表覆盖不到的定性风险需人工判断——收入中断承压月数、")
    out.append("    单收入依赖度、负债与保障期限错配、保障与家庭阶段错配。")
    out.append("    详见 references/01-financial-health-check.md")
    out.append("=" * 66)
    print("\n".join(out))


if __name__ == "__main__":
    sys.exit(main())
