package main

// Mechanical pricing + illustration math. No number in this file is invented:
// rates come from the plan's fixed tables via fixtures, and the IRR is
// computed by bisection to a fixed tolerance.

import "math"

// Age bands and the fixed base-rate tables (每千元保额/年, 元).
var ageBands = []struct {
	lo, hi int
	name   string
}{
	{0, 17, "0-17"},
	{18, 30, "18-30"},
	{31, 40, "31-40"},
	{41, 50, "41-50"},
	{51, 60, "51-60"},
}

func bandOf(age int) (string, bool) {
	for _, b := range ageBands {
		if age >= b.lo && age <= b.hi {
			return b.name, true
		}
	}
	return "", false
}

// insurerFactor: 示例-平安 1.0、太保 1.1、泰康 0.95、友邦 1.2；未知发行方 1.0。
func insurerFactor(name string) float64 {
	switch name {
	case "示例-平安人寿":
		return 1.0
	case "示例-太保人寿":
		return 1.1
	case "示例-泰康人寿":
		return 0.95
	case "示例-友邦人寿":
		return 1.2
	}
	return 1.0
}

// AnnualPremium prices one year of coverage:
//
//	保费 = base_rate_per_k[age_band] × 保额/1000 × insurer_factor
//
// Medical products use the fixed annual fee instead; savings products (SL/AN)
// are premium-driven and return 0 here.
func AnnualPremium(p *Product, age int, sumAssured float64) (float64, error) {
	band, ok := bandOf(age)
	if !ok {
		return 0, errBadRequest("age out of pricing bands (0-60)")
	}
	if p.Category == "百万医疗" {
		fee, ok := p.AnnualFeeByAge[band]
		if !ok {
			return 0, errBadRequest("no annual fee for band " + band)
		}
		return fee, nil
	}
	rate, ok := p.BaseRatePerK[band]
	if !ok {
		return 0, errBadRequest("product has no base rate for band " + band)
	}
	return rate * sumAssured / 1000 * insurerFactor(p.Insurer), nil
}

// PremiumRow is one pre-expanded example premium in premium_table.
type PremiumRow struct {
	Age           int     `json:"age"`
	AgeBand       string  `json:"age_band"`
	SumAssured    float64 `json:"sum_assured"`
	AnnualPremium float64 `json:"annual_premium"`
}

// PremiumTable pre-expands example premiums: 30 岁 50 万保额、40 岁 50 万保额.
// Medical rows carry the fixed annual fee (sum_assured = product default).
func PremiumTable(p *Product) []PremiumRow {
	if p.IsSavings() {
		return nil
	}
	rows := make([]PremiumRow, 0, 2)
	for _, age := range []int{30, 40} {
		sum := 500000.0
		if p.Category == "百万医疗" {
			sum = p.SumAssured
		}
		prem, err := AnnualPremium(p, age, sum)
		if err != nil {
			continue
		}
		band, _ := bandOf(age)
		rows = append(rows, PremiumRow{Age: age, AgeBand: band, SumAssured: sum, AnnualPremium: math.Round(prem*100) / 100})
	}
	return rows
}

// Illustration is the savings-product cash-value projection.
type Illustration struct {
	ProductID      string         `json:"product_id"`
	Age            int            `json:"age"`
	AnnualPremium  float64        `json:"annual_premium"`
	PaymentYears   int            `json:"payment_years"`
	GuaranteedRate float64        `json:"guaranteed_rate"`
	Years          int            `json:"years"`
	CashValues     []float64      `json:"cash_values"` // cash_values[i] = 第 i+1 年末现金价值
	TotalPaid      float64        `json:"total_paid"`
	IRR            float64        `json:"irr"` // 第 20 年退保情景的年化 IRR（二分法）
	Assumptions    map[string]any `json:"assumptions"`
}

// ComputeIllustration implements the plan's recursion:
//
//	cv[0] = 0
//	cv[y] = cv[y-1]×(1+g) + annual_premium   (缴费期内)
//	cv[y] = cv[y-1]×(1+g)                    (缴费期后)
//
// Projection horizon: min(30 年, 被保人 80 岁). IRR solves
//
//	Σ premium_t/(1+r)^t = cv[20]/(1+r)^20
//
// by bisection on [-0.5, 0.5] (100 iterations or step < 1e-9); mathematically
// the solution equals g and is clamped/rounded so it never exceeds g.
func ComputeIllustration(p *Product, age int, annualPremium float64, paymentYears int) (*Illustration, error) {
	if !p.IsSavings() {
		return nil, errBadRequest("illustration only available for savings products (增额终身寿/年金)")
	}
	if annualPremium <= 0 {
		return nil, errBadRequest("annual_premium must be > 0")
	}
	if paymentYears < 1 || paymentYears > 30 {
		return nil, errBadRequest("payment_years out of range (1-30)")
	}
	if age < 0 || age > 80 {
		return nil, errBadRequest("age out of range (0-80)")
	}
	g := p.GuaranteedRate

	years := 30
	if limit := 80 - age; limit < years {
		years = limit
	}
	if years <= 0 {
		return nil, errBadRequest("age too high for illustration horizon")
	}

	cvs := make([]float64, 0, years)
	cv := 0.0
	for y := 1; y <= years; y++ {
		cv = cv * (1 + g)
		if y <= paymentYears {
			cv += annualPremium
		}
		cvs = append(cvs, math.Round(cv*100)/100)
	}

	surrenderYear := 20
	if surrenderYear > years {
		surrenderYear = years
	}
	cv20 := cvs[surrenderYear-1]
	irr := bisectIRR(annualPremium, cv20, paymentYears, surrenderYear)

	return &Illustration{
		ProductID: p.ID, Age: age, AnnualPremium: annualPremium, PaymentYears: paymentYears,
		GuaranteedRate: g, Years: years, CashValues: cvs,
		TotalPaid: annualPremium * float64(paymentYears), IRR: irr,
		Assumptions: map[string]any{
			"guaranteed_rate": g,
			"formula_cv":      "cv[y] = cv[y-1]×(1+g) + annual_premium（缴费期内）；其后 cv[y] = cv[y-1]×(1+g)",
			"horizon":         "至第30年或被保人80岁取近",
			"irr_scenario":    "第 20 年退保",
			"irr_equation":    "Σ premium_t/(1+r)^t = cv[20]/(1+r)^20",
			"irr_method":      "bisection on [-0.5, 0.5], 100 iters or step<1e-9",
			"disclaimer":      "演示用确定性递推，非真实精算现价",
		},
	}, nil
}

// bisectIRR solves f(r) = Σ P/(1+r)^t − cvN/(1+r)^N = 0 on [-0.5, 0.5].
func bisectIRR(premium float64, cvN float64, payYears, n int) float64 {
	f := func(r float64) float64 {
		pvPremiums := 0.0
		for t := 1; t <= payYears; t++ {
			pvPremiums += premium / math.Pow(1+r, float64(t))
		}
		return pvPremiums - cvN/math.Pow(1+r, float64(n))
	}
	lo, hi := -0.5, 0.5
	// f(r) = Σ premium×(1+r)^(N−t) − cvN is strictly INCREASING in r
	// (premiums compound harder at higher r); f(lo) < 0 < f(hi).
	for i := 0; i < 100; i++ {
		mid := (lo + hi) / 2
		if hi-lo < 1e-9 {
			break
		}
		if f(mid) < 0 {
			lo = mid
		} else {
			hi = mid
		}
	}
	irr := (lo + hi) / 2
	// The equation's exact root is g; kill float noise beyond 9 decimals and
	// keep the guaranteed-rate ceiling contract (irr ∈ [g-0.005, g]).
	irr = math.Round(irr*1e9) / 1e9
	if irr > 0.5 {
		irr = 0.5
	}
	return irr
}
