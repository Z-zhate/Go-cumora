#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
五险一金与个人所得税测算（中国大陆，城市可配置）

用法:
  python3 social_insurance_tax.py --city 天津 --salary 20000 --bonus 60000 \
      --hf-rate 12 --children 1 --elderly-only-child --rent

说明:
  - 社保/公积金为省市级统筹, --city 命中 assets/cities.json 则用真实参数;
    未命中则走保守默认值, 并在输出中标注"待核对"。
  - 个税为全国统一口径。
  - 年终奖同时计算"单独计税"与"并入综合所得"两种, 取低者, 并检测临界点陷阱。
"""

import argparse
import json
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
CITIES_PATH = os.path.join(HERE, "..", "assets", "cities.json")

# 综合所得年度税率表: (上限, 税率, 速算扣除数)
YEAR_BRACKETS = [
    (36000, 0.03, 0),
    (144000, 0.10, 2520),
    (300000, 0.20, 16920),
    (420000, 0.25, 31920),
    (660000, 0.30, 52920),
    (960000, 0.35, 85920),
    (float("inf"), 0.45, 181920),
]

# 按月换算税率表(年终奖单独计税用)
MONTH_BRACKETS = [
    (3000, 0.03, 0),
    (12000, 0.10, 210),
    (25000, 0.20, 1410),
    (35000, 0.25, 2660),
    (55000, 0.30, 4410),
    (80000, 0.35, 7160),
    (float("inf"), 0.45, 15160),
]

BASIC_DEDUCTION = 60000  # 5000/月

DEFAULT_CITY = {
    "base_min": 0,
    "base_max": 0,
    "rates": {
        "pension_u": 0.16, "pension_p": 0.08,
        "medical_u": 0.095, "medical_p": 0.02,
        "unemployment_u": 0.005, "unemployment_p": 0.005,
        "injury_u": 0.004,
    },
    "large_medical_monthly": 0,
    "hf": {"base_min": 0, "base_max": 0, "rate_default": 0.05, "rate_range": [0.05, 0.12]},
    "rent_tier": 1500,
}


def load_city(name):
    if not os.path.exists(CITIES_PATH):
        return None, DEFAULT_CITY
    with open(CITIES_PATH, encoding="utf-8") as f:
        data = json.load(f)
    for key, val in data.items():
        if key.startswith("_"):
            continue
        if key == name or name in key or key in name:
            return key, val
    return None, DEFAULT_CITY


def annual_tax(taxable):
    if taxable <= 0:
        return 0.0
    prev = 0
    for cap, rate, quick in YEAR_BRACKETS:
        if taxable <= cap:
            return taxable * rate - quick
        prev = cap
    return taxable * 0.45 - 181920


def bonus_tax(bonus):
    if bonus <= 0:
        return 0.0
    avg = bonus / 12.0
    for cap, rate, quick in MONTH_BRACKETS:
        if avg <= cap:
            return bonus * rate - quick
    return bonus * 0.45 - 15160


def clamp_base(base, lo, hi):
    if lo and base < lo:
        return lo, True
    if hi and base > hi:
        return hi, True
    return base, False


def fmt(x):
    return f"{x:,.2f}"


def main():
    p = argparse.ArgumentParser(description="五险一金与个税测算")
    p.add_argument("--city", default="天津", help="城市名, 如 天津/北京/上海")
    p.add_argument("--salary", type=float, required=True, help="税前月薪(元)")
    p.add_argument("--bonus", type=float, default=0.0, help="年终奖(元)")
    p.add_argument("--base", type=float, default=None, help="社保缴费基数, 默认等于月薪")
    p.add_argument("--hf-base", type=float, default=None, help="公积金缴存基数, 默认同社保基数")
    p.add_argument("--hf-rate", type=float, default=None, help="公积金缴存比例%%, 如 12")
    p.add_argument("--months", type=int, default=12, help="计薪月数")
    p.add_argument("--children", type=int, default=0, help="子女数(每个2000元/月)")
    p.add_argument("--infant", type=int, default=0, help="3岁以下婴幼儿数(每个2000元/月)")
    p.add_argument("--elderly-only-child", action="store_true", help="赡养老人为独生子女(3000元/月)")
    p.add_argument("--elderly-shared", type=float, default=0.0, help="非独生赡养老人月分摊额(<=1500)")
    p.add_argument("--rent", action="store_true", help="申报住房租金扣除")
    p.add_argument("--rent-tier", type=float, default=None, help="住房租金档位, 默认取城市档")
    p.add_argument("--mortgage", action="store_true", help="申报首套房贷利息(1000元/月)")
    p.add_argument("--education", type=float, default=0.0, help="继续教育月扣除(学历400)")
    p.add_argument("--other-monthly", type=float, default=0.0, help="其他月扣除(企业年金/商业健康险等)")
    args = p.parse_args()

    matched, cfg = load_city(args.city)
    hf_cfg = cfg.get("hf", DEFAULT_CITY["hf"])
    rates = cfg.get("rates", DEFAULT_CITY["rates"])

    verified = cfg.get("verified", False)
    if matched:
        city_line = f"{matched}（已收录，{cfg.get('year', '?')}年度标准，生效自 {cfg.get('effective_from', '?')}）"
    else:
        city_line = f"{args.city}（⚠️ 未收录，以下使用保守默认值，请按人社局/公积金中心当年文件核对）"

    base_raw = args.base if args.base is not None else args.salary
    base, clamped = clamp_base(base_raw, cfg.get("base_min", 0), cfg.get("base_max", 0))
    hf_base_raw = args.hf_base if args.hf_base is not None else base_raw
    hf_base, hf_clamped = clamp_base(hf_base_raw, hf_cfg.get("base_min", 0), hf_cfg.get("base_max", 0))
    hf_rate = (args.hf_rate / 100.0) if args.hf_rate is not None else hf_cfg.get("rate_default", 0.05)

    M = args.months
    # 五险(个人部分)
    si_pension = base * rates.get("pension_p", 0.08)
    si_medical = base * rates.get("medical_p", 0.02)
    si_unemploy = base * rates.get("unemployment_p", 0.005)
    large_med = cfg.get("large_medical_monthly", 0)
    si_monthly = si_pension + si_medical + si_unemploy + large_med
    # 单位部分
    emp_pension = base * rates.get("pension_u", 0.16)
    emp_medical = base * rates.get("medical_u", 0.095)
    emp_unemploy = base * rates.get("unemployment_u", 0.005)
    emp_injury = base * rates.get("injury_u", 0.004)
    emp_monthly = emp_pension + emp_medical + emp_unemploy + emp_injury
    # 公积金
    hf_self = hf_base * hf_rate
    hf_comp = hf_base * hf_rate

    # 专项附加扣除(月)
    sp_children = (args.children + args.infant) * 2000
    sp_elderly = 3000 if args.elderly_only_child else args.elderly_shared
    if args.rent and args.mortgage:
        print("⚠️ 住房贷款利息与住房租金不可同时享受，已按房贷利息计算。")
        sp_house = 1000
    elif args.mortgage:
        sp_house = 1000
    elif args.rent:
        sp_house = args.rent_tier if args.rent_tier is not None else cfg.get("rent_tier", 1500)
    else:
        sp_house = 0
    sp_monthly = sp_children + sp_elderly + sp_house + args.education + args.other_monthly

    # 年度汇算
    gross_year = args.salary * M + args.bonus
    si_year = si_monthly * M
    hf_year = hf_self * M
    sp_year = sp_monthly * M
    taxable_combined = gross_year - BASIC_DEDUCTION - si_year - hf_year - sp_year
    tax_combined = annual_tax(taxable_combined)

    # 年终奖单独计税
    taxable_salary_only = args.salary * M - BASIC_DEDUCTION - si_year - hf_year - sp_year
    tax_salary_only = annual_tax(taxable_salary_only)
    tax_bonus_alone = bonus_tax(args.bonus)
    tax_split = tax_salary_only + tax_bonus_alone

    if args.bonus > 0:
        better = "单独计税" if tax_split < tax_combined else "并入综合所得"
        tax_final = min(tax_split, tax_combined)
    else:
        better = "并入综合所得"
        tax_final = tax_combined

    net_year = gross_year - si_year - hf_year - tax_final
    # 到手可支配(公积金个人部分计入资产, 此处单独列示)
    cash_year = gross_year - si_year - tax_final

    out = []
    out.append("=" * 62)
    out.append("五险一金与个人所得税测算")
    out.append("=" * 62)
    out.append(f"城市口径     : {city_line}")
    out.append(f"社保基数     : {fmt(base)} 元/月" + ("  ⚠️ 已按上下限调整" if clamped else ""))
    out.append(f"公积金基数   : {fmt(hf_base)} 元/月" + ("  ⚠️ 已按上下限调整" if hf_clamped else ""))
    out.append(f"公积金比例   : {hf_rate*100:.0f}% (双边)")
    out.append("")
    out.append("【个人月度缴纳】")
    out.append(f"  养老  {rates.get('pension_p',0)*100:.1f}%      : {fmt(si_pension)}")
    out.append(f"  医疗  {rates.get('medical_p',0)*100:.1f}%      : {fmt(si_medical)}")
    out.append(f"  失业  {rates.get('unemployment_p',0)*100:.1f}%      : {fmt(si_unemploy)}")
    if large_med:
        out.append(f"  大额医疗救助  : {fmt(large_med)}")
    out.append(f"  小计(五险)    : {fmt(si_pension+si_medical+si_unemploy+large_med)}")
    out.append(f"  公积金 {hf_rate*100:.0f}%     : {fmt(hf_self)}")
    out.append(f"  合计扣款      : {fmt(si_monthly + hf_self)}")
    out.append("")
    out.append("【单位月度缴纳】(隐性人力成本)")
    out.append(f"  养老/医疗/失业/工伤 : {fmt(emp_monthly)}")
    out.append(f"  公积金            : {fmt(hf_comp)}")
    out.append(f"  合计              : {fmt(emp_monthly + hf_comp)}")
    out.append(f"  → 单位总用工成本   : {fmt(args.salary + emp_monthly + hf_comp)} 元/月")
    out.append("")
    out.append("【专项附加扣除】")
    out.append(f"  月度合计 : {fmt(sp_monthly)} 元 → 年度 {fmt(sp_year)} 元")
    if sp_children:
        out.append(f"    子女/婴幼儿 : {fmt(sp_children)}")
    if sp_elderly:
        out.append(f"    赡养老人   : {fmt(sp_elderly)}")
    if sp_house:
        out.append(f"    住房       : {fmt(sp_house)}")
    if args.education or args.other_monthly:
        out.append(f"    其他       : {fmt(args.education + args.other_monthly)}")
    out.append("")
    out.append("【年度个税】")
    out.append(f"  年度总收入         : {fmt(gross_year)}")
    out.append(f"  − 基本减除 60,000   : -{fmt(BASIC_DEDUCTION)}")
    out.append(f"  − 社保(个人)       : -{fmt(si_year)}")
    out.append(f"  − 公积金(个人)     : -{fmt(hf_year)}")
    out.append(f"  − 专项附加扣除     : -{fmt(sp_year)}")
    out.append(f"  = 应纳税所得额     : {fmt(max(taxable_combined,0))}")
    if args.bonus > 0:
        out.append(f"  方式一 并入综合所得 : {fmt(tax_combined)}")
        out.append(f"  方式二 年终奖单独   : {fmt(tax_split)}")
        out.append(f"  ✅ 较优方式         : {better}，个税 {fmt(tax_final)}")
    else:
        out.append(f"  应纳个税           : {fmt(tax_final)}")
    out.append("")
    out.append("【结果】")
    out.append(f"  年度到手现金       : {fmt(cash_year)}  (月均 {fmt(cash_year/12)})")
    out.append(f"  年度公积金入账(双边): {fmt((hf_self+hf_comp)*M)}  ← 计入净资产, 非花费")
    out.append(f"  年度可支配总额     : {fmt(net_year)}  (月均 {fmt(net_year/12)})")
    out.append(f"  综合税负率         : {tax_final/gross_year*100:.2f}%")
    out.append(f"  五险一金+个税占收入: {(si_year+tax_final)/gross_year*100:.2f}%")

    # 年终奖临界点检测
    if args.bonus > 0:
        thresholds = [36000, 144000, 300000, 420000, 660000, 960000]
        for t in thresholds:
            if t < args.bonus <= t + 2000:
                out.append("")
                out.append(f"  ⚠️ 临界点提示：年终奖 {fmt(args.bonus)} 接近 {t} 元临界点，")
                out.append(f"     多发 1 元可能落入更高税率档，到手反而减少。建议降至 {t} 元。")
                break

    if not verified:
        out.append("")
        out.append("⚠️ 该城市参数未经核实，社保基数与比例请以当地人社局/公积金管理中心当年文件为准。")
    out.append("")
    out.append("注：本测算为研究与规划支持，不构成税务建议。最终以税务机关汇算结果为准。")
    out.append("=" * 62)
    print("\n".join(out))


if __name__ == "__main__":
    sys.exit(main())
