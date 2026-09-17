#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
家庭保障缺口测算（定期寿险 / 重疾 / 意外 / 失能）

用法:
  python3 insurance_gap.py --income 300000 --debt 1200000 \
      --kids 1 --kids-years 18 --living 12000 --support 5000 \
      --liquid 300000 --existing-life 500000 --existing-ci 300000

口径见 references/02-insurance-gap-sizing.md
"""

import argparse
import sys

DISCOUNT = 0.03      # 折现率
EDU_INFLATION = 0.04  # 教育费用通胀
MED_BASE = 500000     # 重疾治疗康复直接支出基准


def pv_annuity(annual, years, discount=DISCOUNT):
    """普通年金现值"""
    if years <= 0 or annual <= 0:
        return 0.0
    return annual * (1 - (1 + discount) ** -years) / discount


def pv_growing(annual, years, growth=EDU_INFLATION, discount=DISCOUNT):
    """增长年金现值（教育金，考虑学费通胀）"""
    if years <= 0 or annual <= 0:
        return 0.0
    if abs(growth - discount) < 1e-9:
        return annual * years / (1 + discount)
    return annual * (1 - ((1 + growth) / (1 + discount)) ** years) / (discount - growth)


def fmt(x):
    return f"{x:,.0f}"


def main():
    p = argparse.ArgumentParser(description="家庭保障缺口测算")
    p.add_argument("--income", type=float, required=True, help="本人年收入(元)")
    p.add_argument("--spouse-income", type=float, default=0.0, help="配偶年收入(元)")
    p.add_argument("--income-share", type=float, default=None,
                   help="本人收入占家庭比%%, 默认用 income/(income+spouse)")
    p.add_argument("--debt", type=float, default=0.0, help="未偿负债总额(房贷+车贷+消费贷)")
    p.add_argument("--debt-years", type=int, default=20, help="负债剩余年限")
    p.add_argument("--living", type=float, default=0.0, help="家庭月必需开支(元)")
    p.add_argument("--replace-years", type=int, default=10, help="收入替代年限, 默认10")
    p.add_argument("--kids", type=int, default=0, help="子女数")
    p.add_argument("--kids-years", type=float, default=0.0, help="子女至经济独立年数")
    p.add_argument("--kid-cost", type=float, default=30000.0, help="每孩年教育+养育费(元)")
    p.add_argument("--support", type=float, default=0.0, help="年赡养父母支出(元)")
    p.add_argument("--support-years", type=int, default=15, help="赡养年限")
    p.add_argument("--funeral", type=float, default=50000.0, help="丧葬善后费用")
    p.add_argument("--liquid", type=float, default=0.0, help="可动用流动资产(不含自住房)")
    p.add_argument("--existing-life", type=float, default=0.0, help="已有寿险保额")
    p.add_argument("--existing-ci", type=float, default=0.0, help="已有重疾保额")
    p.add_argument("--existing-accident", type=float, default=0.0, help="已有意外保额")
    p.add_argument("--social-death", type=float, default=0.0, help="社保抚恤金/丧葬补助")
    p.add_argument("--premium-budget", type=float, default=None, help="年保费预算, 默认取家庭年收入10%")
    args = p.parse_args()

    family_income = args.income + args.spouse_income
    share = args.income_share / 100.0 if args.income_share is not None else (
        args.income / family_income if family_income else 1.0)

    # ---------- 定期寿险：需求法 ----------
    need_debt = args.debt
    need_edu = pv_growing(args.kid_cost * args.kids, args.kids_years) if args.kids else 0
    need_support = pv_annuity(args.support * share, args.support_years)
    need_living = pv_annuity(args.living * 12 * share, args.replace_years)
    need_funeral = args.funeral
    gross_need = need_debt + need_edu + need_support + need_living + need_funeral

    offset_liquid = args.liquid
    offset_existing = args.existing_life
    offset_social = args.social_death
    total_offset = offset_liquid + offset_existing + offset_social
    life_gap = max(gross_need - total_offset, 0)

    # 校验口径
    hlv = pv_annuity(args.income * 0.7, max(args.replace_years, 10))
    dime = args.debt + args.income * args.replace_years + args.debt * 0 + (
        args.kid_cost * args.kids * args.kids_years if args.kids else 0)

    # ---------- 重疾 ----------
    ci_direct = MED_BASE
    ci_income_loss = args.income * 4  # 康复期 3-5 年，取 4
    ci_gross = ci_direct + ci_income_loss
    ci_gap = max(ci_gross - args.existing_ci - args.liquid * 0.3, 0)

    # ---------- 意外 ----------
    acc_target = args.income * 8  # 伤残按比例赔付，需按 5-10 倍配置
    acc_gap = max(acc_target - args.existing_accident, 0)

    # ---------- 失能 ----------
    di_target = args.income * 0.6 * 12 * 0  # 失能险按月给付，此处给年度替代额参考
    di_monthly = args.income * 0.6 / 12

    # ---------- 预算 ----------
    budget = args.premium_budget if args.premium_budget is not None else family_income * 0.10
    budget_used_ratio = None

    out = []
    out.append("=" * 64)
    out.append("家庭保障缺口测算")
    out.append("=" * 64)
    out.append(f"本人年收入 {fmt(args.income)} ｜ 家庭年收入 {fmt(family_income)} ｜ 本人占比 {share*100:.0f}%")
    out.append(f"折现率 {DISCOUNT*100:.0f}% ｜ 教育费通胀 {EDU_INFLATION*100:.0f}%")
    out.append("")
    out.append("【一、定期寿险 — 需求法】")
    out.append(f"  + 未偿负债               {fmt(need_debt)}")
    out.append(f"  + 子女教育金现值         {fmt(need_edu)}" + (f" ({args.kids}孩 × {args.kids_years}年)" if args.kids else ""))
    out.append(f"  + 父母赡养现值           {fmt(need_support)}")
    out.append(f"  + 生活开支替代现值       {fmt(need_living)}  ({args.replace_years}年)")
    out.append(f"  + 丧葬善后               {fmt(need_funeral)}")
    out.append(f"  = 总需求                 {fmt(gross_need)}")
    out.append(f"  − 流动资产               {fmt(offset_liquid)}")
    out.append(f"  − 已有寿险               {fmt(offset_existing)}")
    out.append(f"  − 社保抚恤               {fmt(offset_social)}")
    out.append(f"  = 🔴 寿险缺口             {fmt(life_gap)}")
    out.append("")
    out.append("  交叉校验：")
    out.append(f"    生命价值法(HLV，上限参考) : {fmt(hlv)}")
    out.append(f"    DIME 速算(粗估，不单独用) : {fmt(dime)}")
    out.append(f"    年收入倍数校验(5-10倍)    : {fmt(args.income*5)} – {fmt(args.income*10)}")
    out.append("")
    out.append("【二、重疾险】")
    out.append(f"  + 治疗康复直接支出(基准{MED_BASE/10000:.0f}万)   {fmt(ci_direct)}")
    out.append(f"  + 收入损失补偿(年收入×4)      {fmt(ci_income_loss)}")
    out.append(f"  = 总需求                     {fmt(ci_gross)}")
    out.append(f"  − 已有重疾保额 / 已备资金      {fmt(args.existing_ci + args.liquid*0.3)}")
    out.append(f"  = 🔴 重疾缺口                {fmt(ci_gap)}")
    out.append(f"  ⚠️ 校验：无论如何不低于 50 万；低于 30 万在当前治疗成本下基本无效")
    out.append("")
    out.append("【三、意外险】")
    out.append(f"  目标保额(年收入×8，伤残按比例赔) {fmt(acc_target)}")
    out.append(f"  − 已有意外保额                  {fmt(args.existing_accident)}")
    out.append(f"  = 🔴 意外缺口                   {fmt(acc_gap)}")
    out.append(f"  注：意外伤残按1-10级比例赔付(100%→10%)，保额须按5-10倍年收入配置")
    out.append("")
    out.append("【四、失能收入保障】")
    out.append(f"  建议月度给付额(收入60%)        {fmt(di_monthly)} 元/月")
    out.append(f"  若家庭无失能保障且本人收入占比 >60%，此项优先级高于寿险")
    out.append("")
    out.append("【五、保费预算 — 双十原则】")
    out.append(f"  年保费预算(家庭年收入×10%)     {fmt(budget)}")
    out.append(f"  目标总保额(家庭年收入×10倍)    {fmt(family_income*10)}")
    out.append("  ⚠️ 双十原则未区分家庭阶段与负债结构，仅作粗校验。")
    out.append("  预算不足时降级顺序：优先保额→选定期→选消费型→拉长缴费期，")
    out.append("                    绝不先砍保额去买终身。")
    out.append("")
    out.append("【六、填补优先级】")
    priority = []
    priority.append(("百万医疗", "人人必备，先看保证续保与外购药责任"))
    priority.append(("意外险", f"缺口 {fmt(acc_gap)}，百元级杠杆最高"))
    if life_gap > 0:
        priority.append(("定期寿险", f"缺口 {fmt(life_gap)}，期限≥负债剩余年限"))
    if ci_gap > 0:
        priority.append(("重疾险", f"缺口 {fmt(ci_gap)}，50万起"))
    priority.append(("小额医疗", "补百万医疗1万免赔额，儿童/老人优先"))
    priority.append(("失能险", f"建议月给付 {fmt(di_monthly)}"))
    priority.append(("年金/终身寿", "最后，且需基础保障配齐+税优账户缴满后"))
    for i, (name, note) in enumerate(priority, 1):
        out.append(f"  {i}. {name} — {note}")
    out.append("")
    out.append("注：本测算为研究与规划支持，不构成保险销售建议。")
    out.append("    投保须经持牌顾问，并以保险条款原文为准。")
    out.append("=" * 64)
    print("\n".join(out))


if __name__ == "__main__":
    sys.exit(main())
