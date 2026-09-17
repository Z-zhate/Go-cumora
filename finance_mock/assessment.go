package main

// Mechanical risk-item and data-gap extraction. Every item carries the raw
// evidence it was derived from — the skill must cite evidence, interpret, and
// advise; it must not invent items the server did not produce.

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

type RiskItem struct {
	ID         string         `json:"id"`
	Category   string         `json:"category"`
	Severity   string         `json:"severity"` // high | medium | low
	Member     string         `json:"member,omitempty"`
	Evidence   map[string]any `json:"evidence"`
	Rule       string         `json:"rule"`
	Impact     string         `json:"impact"`
	AdviceHint string         `json:"advice_hint"`
}

type DataGap struct {
	ID           string   `json:"id"`
	Field        string   `json:"field"`
	WhyNeeded    string   `json:"why_needed"`
	HowToCollect string   `json:"how_to_collect"`
	Affects      []string `json:"affects"`
}

type Assessment struct {
	HouseholdID string         `json:"household_id"`
	RiskItems   []RiskItem     `json:"risk_items"`
	DataGaps    []DataGap      `json:"data_gaps"`
	Assumptions map[string]any `json:"assumptions"`
}

var sevRank = map[string]int{"high": 0, "medium": 1, "low": 2}

func ComputeAssessment(h *Household, now time.Time) Assessment {
	items := make([]RiskItem, 0, 8)
	add := func(it RiskItem) {
		if it.Evidence == nil {
			it.Evidence = map[string]any{}
		}
		items = append(items, it)
	}

	liquid := h.LiquidAssets()
	monthlyExp := h.MonthlyExpenses.Total()
	familyIncome := h.FamilyAnnualIncome()
	gap := ComputeGap(h, now)

	// ── 健康核保 / 职业类别（逐成员）─────────────────────────
	for i := range h.Members {
		m := &h.Members[i]
		if len(m.HealthFlags) > 0 {
			add(RiskItem{
				ID: "R-HEALTH-" + m.Name, Category: "健康核保", Severity: "high", Member: m.Name,
				Evidence:   map[string]any{"health_flags": m.HealthFlags},
				Rule:       "health_flags 非空 → 所有 health_notice=true 的产品（重疾/医疗/寿险）核保结论可能为除外/加费/延期",
				Impact:     "相关险种可能被除外责任、加费或延期，需核保前置而非直接投保",
				AdviceHint: "投保前做智能核保/人工预审；优先选核保口径宽松的产品；如实告知避免理赔纠纷",
			})
		}
		if m.OccupationClass >= 3 {
			add(RiskItem{
				ID: "R-OCCUPATION-" + m.Name, Category: "职业类别", Severity: "medium", Member: m.Name,
				Evidence:   map[string]any{"occupation_class": m.OccupationClass, "occupation": m.Occupation},
				Rule:       "occupation_class ≥ 3 → 意外/寿险费率上浮，部分产品拒保",
				Impact:     "可投产品池收窄，费率上浮",
				AdviceHint: "按 1-4 类职业筛产品；高危职业优先选明确承保该类别的意外险",
			})
		}
		if m.Smoker {
			ci := h.assured("重疾")
			add(RiskItem{
				ID: "R-SMOKER-" + m.Name, Category: "健康核保", Severity: "low", Member: m.Name,
				Evidence:   map[string]any{"smoker": true, "existing_ci_assured": ci},
				Rule:       "smoker=true → 寿险/重疾费率上浮；无重疾保额时风险放大",
				Impact:     "核保费率上浮 10%-30%，重疾发生率更高",
				AdviceHint: "告知吸烟实情；重疾/寿险保额适当上浮；优先戒烟后满 12 个月再核保可降档",
			})
		}
	}

	// ── 收入结构 ────────────────────────────────────────────
	earningAdults := 0
	topEarner := ""
	topIncome := 0.0
	for i := range h.Members {
		m := &h.Members[i]
		if m.Age >= 18 && m.AnnualIncome > 0 {
			earningAdults++
			if m.AnnualIncome > topIncome {
				topIncome, topEarner = m.AnnualIncome, m.Name
			}
		}
	}
	adults := 0
	for i := range h.Members {
		if h.Members[i].Age >= 18 {
			adults++
		}
	}
	if adults > 1 && earningAdults == 1 {
		add(RiskItem{
			ID: "R-SINGLE-INCOME", Category: "收入结构", Severity: "high", Member: topEarner,
			Evidence:   map[string]any{"earning_adults": earningAdults, "adults": adults, "top_income": topIncome},
			Rule:       "家庭仅一名收入成员 → 收入中断风险集中",
			Impact:     "该成员失能/身故将直接中断家庭现金流，寿险+失能保障优先级最高",
			AdviceHint: "顶梁柱寿险保额按缺口上限配齐；考虑失能/收入保障险种；提高应急金至 6-12 个月",
		})
	}
	if h.IncomeStability == "自由职业" {
		add(RiskItem{
			ID: "R-INCOME-VOLATILITY", Category: "收入结构", Severity: "medium",
			Evidence:   map[string]any{"income_stability": h.IncomeStability, "annual_income": familyIncome},
			Rule:       "income_stability=自由职业 → 收入波动大，年度间不可比",
			Impact:     "按高点年份数据配置的保费可能在中低收入年份断缴",
			AdviceHint: "保额按低年份收入校准；缴费期选长摊降低年缴压力；应急金上调至 12 个月",
		})
	}

	// ── 负债刚性（CN 口径：>40% 拉满，30%-40% 警戒）────────────
	debtMonthly := 0.0
	for _, l := range h.Liabilities {
		debtMonthly += l.MonthlyPayment
	}
	if h.MonthlyIncomeTotal > 0 {
		ratio := debtMonthly / h.MonthlyIncomeTotal
		if ratio > 0.4 {
			add(RiskItem{
				ID: "R-DEBT-RIGIDITY", Category: "负债", Severity: "high",
				Evidence:   map[string]any{"monthly_debt_payment": debtMonthly, "monthly_income": h.MonthlyIncomeTotal, "ratio": round4(ratio)},
				Rule:       "月负债还款 / 月收入 > 40%（CN 负债刚性红线）",
				Impact:     "现金流对收入中断极度敏感，寿险与失能保障优先级拉满",
				AdviceHint: "寿险保额至少覆盖贷款余额；与负债期限匹配；避免新增刚性负债",
			})
		} else if ratio > 0.3 {
			add(RiskItem{
				ID: "R-DEBT-RIGIDITY", Category: "负债", Severity: "medium",
				Evidence:   map[string]any{"monthly_debt_payment": debtMonthly, "monthly_income": h.MonthlyIncomeTotal, "ratio": round4(ratio)},
				Rule:       "月负债还款 / 月收入 30%-40%（警戒区）",
				Impact:     "负债挤占保障预算，需控制新增贷款",
				AdviceHint: "优先保额型定期产品；新贷款前先补齐保障缺口",
			})
		}
	}

	// ── 应急金（有房贷/子女取 6 个月线，否则 3 个月）────────────
	hasMortgage := false
	hasKids := false
	for _, l := range h.Liabilities {
		if strings.Contains(l.Type, "房贷") {
			hasMortgage = true
		}
	}
	for i := range h.Members {
		if h.Members[i].Age < 18 {
			hasKids = true
		}
	}
	threshold := 3.0
	if hasMortgage || hasKids {
		threshold = 6.0
	}
	if monthlyExp > 0 {
		months := liquid / monthlyExp
		if months < 3 {
			add(RiskItem{
				ID: "R-EMERGENCY", Category: "流动性", Severity: "high",
				Evidence:   map[string]any{"liquid_assets": liquid, "monthly_expenses": monthlyExp, "coverage_months": round4(months)},
				Rule:       "应急金 < 3 个月支出",
				Impact:     "小额意外支出即需动用投资或举债",
				AdviceHint: "先补足 3-6 个月支出至货币类资产，再谈商业保险配置",
			})
		} else if months < threshold {
			add(RiskItem{
				ID: "R-EMERGENCY", Category: "流动性", Severity: "medium",
				Evidence:   map[string]any{"liquid_assets": liquid, "monthly_expenses": monthlyExp, "coverage_months": round4(months), "threshold_months": threshold},
				Rule:       "有房贷或子女 → 应急金标准 6 个月，当前未达标",
				Impact:     "收入中断 6 个月内需变卖投资",
				AdviceHint: "应急金补足至 6 个月支出（货币基金/活期）",
			})
		}
	}

	// ── 保障缺口（直接引用 /gap 数字）────────────────────────
	if gap.LifeGap > 0 {
		add(RiskItem{
			ID: "R-LIFE-GAP", Category: "保障缺口", Severity: "high",
			Evidence:   map[string]any{"life_gap": gap.LifeGap, "inputs": gap.Inputs},
			Rule:       "/gap life_gap > 0（需求法：贷款+教育目标+10×年支出−流动资产−已有寿险）",
			Impact:     "经济支柱身故后家庭目标无法兑现",
			AdviceHint: "优先定期寿险补缺口，保额≈life_gap，期限覆盖贷款剩余年限",
		})
	}
	if gap.CriticalIllnessGap > 0 {
		add(RiskItem{
			ID: "R-CI-GAP", Category: "保障缺口", Severity: "high",
			Evidence:   map[string]any{"critical_illness_gap": gap.CriticalIllnessGap, "family_annual_income": familyIncome},
			Rule:       "/gap critical_illness_gap > 0（3×家庭年收入−已有重疾保额）",
			Impact:     "重疾后 3-5 年收入损失无覆盖，治疗康复资金不足",
			AdviceHint: "按缺口配置重疾保额，收入越高成员保额越高；核保异常成员先预审",
		})
	}
	if gap.AccidentGap > 0 {
		add(RiskItem{
			ID: "R-ACCIDENT-GAP", Category: "保障缺口", Severity: "medium",
			Evidence:   map[string]any{"accident_gap": gap.AccidentGap, "annual_expenses": gap.Inputs["annual_expenses"]},
			Rule:       "/gap accident_gap > 0（5×年支出−已有意外保额）",
			Impact:     "意外伤残按等级比例赔付，保额不足时高等级伤残覆盖不够",
			AdviceHint: "综合意外险补齐，关注意外医疗 0 免赔、不限社保目录",
		})
	}
	for _, ms := range gap.MedicalStatus {
		if !ms.HasMajorMedical {
			add(RiskItem{
				ID: "R-MEDICAL-" + ms.Member, Category: "保障缺口", Severity: "high", Member: ms.Member,
				Evidence:   map[string]any{"has_major_medical": false},
				Rule:       "/gap medical_status：该成人无百万医疗",
				Impact:     "大病封顶线以上与目录外费用全额自担",
				AdviceHint: "第一优先补百万医疗（看保证续保条款），核保异常成员先预审",
			})
		}
	}

	// ── 顶梁柱无商业保单 ────────────────────────────────────
	if topEarner != "" {
		hasAny := false
		for _, p := range h.Policies {
			if p.Status == "有效" && p.Insured == topEarner {
				hasAny = true
			}
		}
		if !hasAny {
			add(RiskItem{
				ID: "R-NO-POLICY-TOP", Category: "保障结构", Severity: "high", Member: topEarner,
				Evidence:   map[string]any{"top_earner": topEarner, "annual_income": topIncome},
				Rule:       "最高收入成员无任何有效商业保单",
				Impact:     "家庭最大现金流贡献者风险完全裸奔",
				AdviceHint: "按 医疗→重疾→定寿→意外 顺序尽快配置",
			})
		}
	}

	// ── 保费预算（CN 双十参考：5%-10% 健康）──────────────────
	premiumTotal := 0.0
	for _, p := range h.Policies {
		if p.Status == "有效" {
			premiumTotal += p.AnnualPremium
		}
	}
	if familyIncome > 0 {
		pr := premiumTotal / familyIncome
		switch {
		case pr > 0.15:
			add(RiskItem{
				ID: "R-PREMIUM-BUDGET", Category: "预算", Severity: "medium",
				Evidence:   map[string]any{"annual_premium": premiumTotal, "family_income": familyIncome, "ratio": round4(pr)},
				Rule:       "年保费 / 家庭年收入 > 15%（双十原则上限外）",
				Impact:     "保费挤占现金流，存在断缴退保风险",
				AdviceHint: "砍储蓄型额度、拉长缴费期，不砍保障型保额",
			})
		case pr < 0.05:
			add(RiskItem{
				ID: "R-PREMIUM-BUDGET", Category: "预算", Severity: "low",
				Evidence:   map[string]any{"annual_premium": premiumTotal, "family_income": familyIncome, "ratio": round4(pr)},
				Rule:       "年保费 / 家庭年收入 < 5%（双十原则下限外）",
				Impact:     "保障投入不足，缺口大概率未覆盖",
				AdviceHint: "在预算上限内优先补保障型缺口（配合 /gap 数字）",
			})
		}
	}

	// ── 赡养责任 ────────────────────────────────────────────
	for i := range h.Members {
		m := &h.Members[i]
		if m.ElderlySupport.Count > 0 {
			add(RiskItem{
				ID: "R-ELDERLY-" + m.Name, Category: "家庭责任", Severity: "medium", Member: m.Name,
				Evidence:   map[string]any{"elderly_support_count": m.ElderlySupport.Count, "elderly_support_monthly": m.ElderlySupport.Monthly},
				Rule:       "elderly_support.count > 0 → 存在持续赡养现金流责任",
				Impact:     "该成员身故/失能后赡养支出无着落",
				AdviceHint: "定期寿险保额计入赡养现值；父母医疗状况列入信息收集",
			})
		}
	}

	// ── 目标资金缺口（projections required_monthly > 0）────────
	proj := ComputeProjections(h, 2.5, now)
	for _, g := range proj.Goals {
		if g.RequiredMonthly > 0 {
			add(RiskItem{
				ID: "R-GOAL-" + strings.ToUpper(g.Type) + "-" + strconv.Itoa(g.TargetYear), Category: "目标资金", Severity: "medium",
				Evidence:   map[string]any{"goal_type": g.Type, "target_year": g.TargetYear, "funding_gap_fv": g.FundingGapFV, "required_monthly": g.RequiredMonthly},
				Rule:       "/projections?rate=2.5 该目标 required_monthly > 0",
				Impact:     "目标现值经通胀放大后超出流动资产增长",
				AdviceHint: "按 required_monthly 做定投/储蓄安排，期限短的目标用低波动资产",
			})
		}
	}

	sort.SliceStable(items, func(i, j int) bool {
		if sevRank[items[i].Severity] != sevRank[items[j].Severity] {
			return sevRank[items[i].Severity] < sevRank[items[j].Severity]
		}
		return items[i].ID < items[j].ID
	})

	return Assessment{
		HouseholdID: h.HouseholdID,
		RiskItems:   items,
		DataGaps:    computeDataGaps(h),
		Assumptions: map[string]any{
			"generated_at":            now.UTC().Format(time.RFC3339),
			"debt_ratio_thresholds":   ">40% high, 30%-40% medium（CN 负债刚性口径）",
			"emergency_thresholds":    "3 个月普线；有房贷或子女 6 个月",
			"premium_ratio_reference": "双十原则 5%-15% 区间外提示",
			"gap_source":              "同 /gap 公式，数字以 /gap 为准",
			"projection_rate":         "2.5%（/projections 默认）",
			"disclaimer":              "risk_items 为机械规则产出，解读与建议由技能结合 references 完成",
		},
	}
}

// computeDataGaps lists schema-absent information that materially affects the
// analysis, with how to collect it. Mechanically derived from field presence.
func computeDataGaps(h *Household) []DataGap {
	gaps := []DataGap{}
	hasSS := false
	hasFund := false
	for i := range h.Members {
		m := &h.Members[i]
		if m.SocialSecurity.Type == "职工" || m.SocialSecurity.Type == "居民" || m.SocialSecurity.Type == "灵活就业" {
			hasSS = true
		}
		if m.HousingFundMthly > 0 {
			hasFund = true
		}
	}
	if len(h.Members) > 0 && strings.HasPrefix(h.Members[0].Housing.Tenure, "自有") {
		gaps = append(gaps, DataGap{
			ID: "GAP-HOUSING-VALUE", Field: "房产市值（自住房/商铺）",
			WhyNeeded:    "净资产、房贷占净资产比、传承与置换目标测算",
			HowToCollect: "询问客户当前市场估值或近期成交参考",
			Affects:      []string{"financial_health.mortgage_to_networth", "goals.housing", "goals.legacy"},
		})
	}
	if hasSS {
		gaps = append(gaps, DataGap{
			ID: "GAP-SS-YEARS", Field: "社保缴费年限与个人账户余额",
			WhyNeeded:    "养老金替代率预估、医疗账户垫付能力",
			HowToCollect: "社保 APP / 12333 查询各成员缴费年限与个人账户",
			Affects:      []string{"goals.retirement", "references/04 口径校准"},
		})
	}
	if hasFund {
		gaps = append(gaps, DataGap{
			ID: "GAP-HF-BALANCE", Field: "公积金账户余额",
			WhyNeeded:    "强制性储蓄计入资产，购房/租房提取安排",
			HowToCollect: "公积金中心 APP 查询余额与缴存地",
			Affects:      []string{"净资产口径", "goals.housing"},
		})
	}
	for i := range h.Members {
		if h.Members[i].ElderlySupport.Count > 0 {
			gaps = append(gaps, DataGap{
				ID: "GAP-ELDERLY-DETAIL", Field: "被赡养父母年龄与医疗/养老状况",
				WhyNeeded:    "赡养现金流年限估计、医疗储备规模",
				HowToCollect: "询问父母年龄、医保类型、慢病情况",
				Affects:      []string{"life_gap 赡养现值", "goals.medical"},
			})
			break
		}
	}
	if len(h.Policies) > 0 {
		gaps = append(gaps, DataGap{
			ID: "GAP-BENEFICIARY", Field: "已有保单受益人指定与顺序",
			WhyNeeded:    "理赔流向、债务隔离与传承意图核对",
			HowToCollect: "核对每张保单受益人字段与指定模式（法定/指定）",
			Affects:      []string{"goals.legacy", "九维对比-理赔维度"},
		})
	}
	if h.PrivateEquity != nil {
		gaps = append(gaps, DataGap{
			ID: "GAP-EQUITY-LIAB", Field: "企业或有负债/对外担保与股权流动性安排",
			WhyNeeded:    "经营贷与个人资产的隔离边界、传承可行性",
			HowToCollect: "企业征信报告、担保合同、公司章程",
			Affects:      []string{"life_gap 债务口径", "goals.legacy"},
		})
	}
	return gaps
}

func round4(v float64) float64 { return math.Round(v*10000) / 10000 }
