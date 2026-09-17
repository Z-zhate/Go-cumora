package main

// Fixed gap / projection formulas. The LLM must never do these numbers by
// hand: the API is the single source of truth, and the response echoes its
// assumptions and raw inputs so callers can audit every figure.

import (
	"math"
	"strings"
	"time"
)

const (
	lifeIncomeReplacementYears = 10
	ciIncomeMultiple           = 3
	accidentExpenseMultiple    = 5
)

// LiquidAssets = 存款 + 理财 + 基金现值 + 股票现值 + 国债.
func (h *Household) LiquidAssets() float64 {
	sum := 0.0
	for _, d := range h.Deposits {
		sum += d.Amount
	}
	for _, w := range h.WealthMgmt {
		sum += w.Amount
	}
	for _, f := range h.Funds {
		sum += f.Value
	}
	for _, s := range h.Stocks {
		sum += s.Amount
	}
	for _, b := range h.Bonds {
		sum += b.Amount
	}
	return sum
}

func (h *Household) AnnualExpenses() float64 { return h.MonthlyExpenses.Total() * 12 }

func (h *Household) FamilyAnnualIncome() float64 {
	sum := 0.0
	for _, m := range h.Members {
		sum += m.AnnualIncome
	}
	return sum
}

// termLoanBalance sums long-term loan balances (房贷/商铺贷/经营贷/车贷),
// excluding revolving consumer debt (信用卡分期/消费贷).
func (h *Household) termLoanBalance() float64 {
	sum := 0.0
	for _, l := range h.Liabilities {
		if isTermLoan(l.Type) {
			sum += l.Balance
		}
	}
	return sum
}

func isTermLoan(t string) bool {
	switch t {
	case "信用卡分期", "消费贷", "消费贷款":
		return false
	}
	return strings.Contains(t, "贷")
}

// assured sums sum_assured of policies whose type matches any of the keywords.
func (h *Household) assured(keywords ...string) float64 {
	sum := 0.0
	for _, p := range h.Policies {
		if p.Status != "有效" {
			continue
		}
		for _, kw := range keywords {
			if strings.Contains(p.Type, kw) {
				sum += p.SumAssured
				break
			}
		}
	}
	return sum
}

// GapResult is the payload of GET /households/{id}/gap.
type GapResult struct {
	HouseholdID        string             `json:"household_id"`
	LifeGap            float64            `json:"life_gap"`
	CriticalIllnessGap float64            `json:"critical_illness_gap"`
	AccidentGap        float64            `json:"accident_gap"`
	MedicalStatus      []MedicalStatus    `json:"medical_status"`
	UnderwritingFlags  []UnderwritingFlag `json:"underwriting_flags"`
	Assumptions        map[string]any     `json:"assumptions"`
	Inputs             map[string]any     `json:"inputs"`
}

type MedicalStatus struct {
	Member          string `json:"member"`
	HasMajorMedical bool   `json:"has_major_medical"`
}

type UnderwritingFlag struct {
	Member          string   `json:"member"`
	HealthFlags     []string `json:"health_flags"`
	OccupationClass int      `json:"occupation_class"`
}

func hasMajorMedical(h *Household, m *Member) bool {
	for _, p := range h.Policies {
		if p.Status == "有效" && p.Insured == m.Name && strings.Contains(p.Type, "医疗") {
			return true
		}
	}
	return false
}

func ComputeGap(h *Household, now time.Time) GapResult {
	liquid := h.LiquidAssets()
	annualExp := h.AnnualExpenses()
	familyIncome := h.FamilyAnnualIncome()
	debt := h.termLoanBalance()

	eduPV := 0.0
	for _, g := range h.Goals {
		if g.Type == "education" {
			eduPV += g.TargetValuePV
		}
	}

	lifeAssured := h.assured("寿险", "寿")
	ciAssured := h.assured("重疾")
	accidentAssured := h.assured("意外")

	lifeGap := clamp0(debt + eduPV + float64(lifeIncomeReplacementYears)*annualExp - liquid - lifeAssured)
	ciGap := clamp0(float64(ciIncomeMultiple)*familyIncome - ciAssured)
	accGap := clamp0(float64(accidentExpenseMultiple)*annualExp - accidentAssured)

	medical := make([]MedicalStatus, 0, len(h.Members))
	flags := make([]UnderwritingFlag, 0)
	for i := range h.Members {
		m := &h.Members[i]
		if m.Age >= 18 {
			medical = append(medical, MedicalStatus{Member: m.Name, HasMajorMedical: hasMajorMedical(h, m)})
		}
		if len(m.HealthFlags) > 0 || m.OccupationClass >= 3 {
			hf := m.HealthFlags
			if hf == nil {
				hf = []string{}
			}
			flags = append(flags, UnderwritingFlag{Member: m.Name, HealthFlags: hf, OccupationClass: m.OccupationClass})
		}
	}

	return GapResult{
		HouseholdID:        h.HouseholdID,
		LifeGap:            lifeGap,
		CriticalIllnessGap: ciGap,
		AccidentGap:        accGap,
		MedicalStatus:      medical,
		UnderwritingFlags:  flags,
		Assumptions: map[string]any{
			"formula_life":                  "max(0, 期限类贷款余额 + Σ教育目标现值 + 10×年支出 − 流动资产 − 已有寿险保额)",
			"formula_ci":                    "max(0, 3×家庭年收入(税前) − 已有重疾保额)",
			"formula_accident":              "max(0, 5×年支出 − 已有意外保额)",
			"liquid_assets_formula":         "存款+理财+基金现值+股票现值+国债（不含房产、车辆、股权）",
			"debt_scope":                    "liabilities 中期限类贷款（房贷/商铺贷/经营贷/车贷等）；信用卡分期与消费贷不计",
			"life_income_replacement_years": lifeIncomeReplacementYears,
			"ci_income_multiple":            ciIncomeMultiple,
			"accident_expense_multiple":     accidentExpenseMultiple,
			"adult_age_min":                 18,
		},
		Inputs: map[string]any{
			"term_loan_balance":         debt,
			"total_liabilities":         sumLiabilities(h),
			"education_goals_pv":        eduPV,
			"annual_expenses":           annualExp,
			"liquid_assets":             liquid,
			"family_annual_income":      familyIncome,
			"existing_life_assured":     lifeAssured,
			"existing_ci_assured":       ciAssured,
			"existing_accident_assured": accidentAssured,
			"computed_at":               now.UTC().Format(time.RFC3339),
		},
	}
}

func sumLiabilities(h *Household) float64 {
	sum := 0.0
	for _, l := range h.Liabilities {
		sum += l.Balance
	}
	return sum
}

func clamp0(v float64) float64 {
	if v < 0 {
		return 0
	}
	return math.Round(v*100) / 100
}

// Projection is one goal's funding projection for GET /households/{id}/projections.
type Projection struct {
	Type            string  `json:"type"`
	Note            string  `json:"note"`
	TargetYear      int     `json:"target_year"`
	Years           int     `json:"years"`
	TargetValuePV   float64 `json:"target_value_pv"`
	TargetFV        float64 `json:"target_fv"`
	AssetFV         float64 `json:"asset_fv"`
	FundingGapFV    float64 `json:"funding_gap_fv"`
	RequiredMonthly float64 `json:"required_monthly"`
}

type ProjectionResult struct {
	HouseholdID string         `json:"household_id"`
	Rate        float64        `json:"rate"`
	Assumptions map[string]any `json:"assumptions"`
	Goals       []Projection   `json:"goals"`
}

// ComputeProjections implements:
//
//	target_fv = pv×(1+r)^n
//	asset_fv  = 流动资产×(1+r)^n
//	required_monthly = max(0, target_fv − asset_fv) × (r/12) / ((1+r/12)^(12n) − 1)
//
// rate is given in percent (2.5 → r=0.025); n = target_year − current year.
func ComputeProjections(h *Household, ratePct float64, now time.Time) ProjectionResult {
	r := ratePct / 100
	thisYear := now.Year()
	liquid := h.LiquidAssets()

	goals := make([]Projection, 0, len(h.Goals))
	for _, g := range h.Goals {
		n := g.TargetYear - thisYear
		if n < 0 {
			n = 0
		}
		targetFV := g.TargetValuePV * math.Pow(1+r, float64(n))
		assetFV := liquid * math.Pow(1+r, float64(n))
		gap := clamp0(targetFV - assetFV)
		var required float64
		if n > 0 && r > 0 {
			required = gap * (r / 12) / (math.Pow(1+r/12, float64(12*n)) - 1)
		} else if n > 0 {
			required = gap / float64(12*n)
		} else {
			required = gap
		}
		required = math.Round(required*100) / 100
		goals = append(goals, Projection{
			Type: g.Type, Note: g.Note, TargetYear: g.TargetYear, Years: n,
			TargetValuePV: g.TargetValuePV, TargetFV: round2(targetFV), AssetFV: round2(assetFV),
			FundingGapFV: gap, RequiredMonthly: required,
		})
	}

	return ProjectionResult{
		HouseholdID: h.HouseholdID,
		Rate:        ratePct,
		Assumptions: map[string]any{
			"rate_pct":          ratePct,
			"r":                 r,
			"formula_target_fv": "target_fv = pv×(1+r)^n",
			"formula_asset_fv":  "asset_fv = 流动资产×(1+r)^n",
			"formula_required":  "required_monthly = max(0, target_fv − asset_fv) × (r/12) / ((1+r/12)^(12n) − 1)",
			"n":                 "target_year − 当前年份",
			"liquid_assets":     liquid,
		},
		Goals: goals,
	}
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }
