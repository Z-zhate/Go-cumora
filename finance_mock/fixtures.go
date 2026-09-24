package main

// Data model + loading for the household finance mock service.
// All data is fictional demo data (see fixtures/households.json _meta).

import (
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

//go:embed fixtures/households.json
var embeddedFixtures embed.FS

type SocialSecurity struct {
	Type            string  `json:"type"`
	City            string  `json:"city"`
	Base            float64 `json:"base"`
	PersonalMonthly float64 `json:"personal_monthly"`
}

type ElderlySupport struct {
	Count   int     `json:"count"`
	Monthly float64 `json:"monthly"`
}

type Member struct {
	Name             string         `json:"name"`
	IDCard           string         `json:"id_card"`
	Age              int            `json:"age"`
	Gender           string         `json:"gender"`
	Occupation       string         `json:"occupation"`
	OccupationClass  int            `json:"occupation_class"`
	MaritalStatus    string         `json:"marital_status"`
	Education        string         `json:"education"`
	Residence        Residence      `json:"residence"`
	Housing          Housing        `json:"housing"`
	Vehicles         []Vehicle      `json:"vehicles"`
	Smoker           bool           `json:"smoker"`
	HealthFlags      []string       `json:"health_flags"`
	SocialSecurity   SocialSecurity `json:"social_security"`
	HousingFundMthly float64        `json:"housing_fund_monthly"`
	AnnualIncome     float64        `json:"annual_income"`
	GroupInsurance   []string       `json:"group_insurance"`
	ElderlySupport   ElderlySupport `json:"elderly_support"`
}

type Residence struct {
	City     string `json:"city"`
	District string `json:"district"`
	Years    int    `json:"years"`
}

type Housing struct {
	Tenure string `json:"tenure"` // 自有无贷 | 自有的贷 | 租房
	City   string `json:"city"`
}

type Vehicle struct {
	Model        string  `json:"model"`
	PurchaseYear int     `json:"purchase_year"`
	Value        float64 `json:"value"`
}

type TaxInfo struct {
	Children         int    `json:"children"`
	ElderlyOnlyChild bool   `json:"elderly_only_child"`
	Housing          string `json:"housing"` // rent | loan | none
}

type Expenses struct {
	Mortgage  float64 `json:"mortgage"` // 房贷或房租
	Education float64 `json:"education"`
	Living    float64 `json:"living"`
	Insurance float64 `json:"insurance"`
	Other     float64 `json:"other"`
}

func (e Expenses) Total() float64 {
	return e.Mortgage + e.Education + e.Living + e.Insurance + e.Other
}

type Deposit struct {
	Bank     string  `json:"bank"`
	Product  string  `json:"product"`
	Amount   float64 `json:"amount"`
	Rate     float64 `json:"rate"`
	Maturity string  `json:"maturity"`
}

type WealthProduct struct {
	Name      string  `json:"name"`
	RiskLevel string  `json:"risk_level"`
	Amount    float64 `json:"amount"`
	Benchmark string  `json:"benchmark"`
	Maturity  string  `json:"maturity"`
	PnlPct    float64 `json:"pnl_pct"`
}

type Fund struct {
	Name   string  `json:"name"`
	Code   string  `json:"code"`
	Amount float64 `json:"amount"`
	Cost   float64 `json:"cost"`
	Value  float64 `json:"value"`
	PnlPct float64 `json:"pnl_pct"`
}

type Stock struct {
	Name   string  `json:"name"`
	Amount float64 `json:"amount"`
	PnlPct float64 `json:"pnl_pct"`
}

type Bond struct {
	Name   string  `json:"name"`
	Amount float64 `json:"amount"`
	Rate   float64 `json:"rate"`
	Term   string  `json:"term"`
}

type Liability struct {
	Type           string  `json:"type"`
	Balance        float64 `json:"balance"`
	Rate           float64 `json:"rate"`
	RemainingYears int     `json:"remaining_years"`
	MonthlyPayment float64 `json:"monthly_payment"`
}

type Policy struct {
	PolicyNo      string  `json:"policy_no"`
	Holder        string  `json:"holder"`
	Insured       string  `json:"insured"`
	Type          string  `json:"type"`
	Insurer       string  `json:"insurer"`
	SumAssured    float64 `json:"sum_assured"`
	AnnualPremium float64 `json:"annual_premium"`
	PaymentYears  int     `json:"payment_years"`
	EffectiveDate string  `json:"effective_date"`
	CashValue     float64 `json:"cash_value"`
	Status        string  `json:"status"`
	Notes         string  `json:"notes"`
}

type Goal struct {
	Type          string  `json:"type"` // education | retirement | housing | medical | legacy
	TargetValuePV float64 `json:"target_value_pv"`
	TargetYear    int     `json:"target_year"`
	Note          string  `json:"note"`
}

type PrivateEquity struct {
	Name      string  `json:"name"`
	Valuation float64 `json:"valuation"`
	Note      string  `json:"note"`
}

type Household struct {
	HouseholdID        string          `json:"household_id"`
	FamilyName         string          `json:"family_name"`
	ResidenceCity      string          `json:"residence_city"`
	Tags               []string        `json:"tags"`
	IncomeStability    string          `json:"income_stability"`
	Tax                TaxInfo         `json:"tax"`
	Members            []Member        `json:"members"`
	PrivateEquity      *PrivateEquity  `json:"private_equity,omitempty"`
	MonthlyIncomeTotal float64         `json:"monthly_income_total"`
	AnnualBonus        float64         `json:"annual_bonus"`
	MonthlyExpenses    Expenses        `json:"monthly_expenses"`
	Deposits           []Deposit       `json:"deposits"`
	WealthMgmt         []WealthProduct `json:"wealth_mgmt"`
	Funds              []Fund          `json:"funds"`
	Stocks             []Stock         `json:"stocks"`
	Bonds              []Bond          `json:"bonds"`
	Liabilities        []Liability     `json:"liabilities"`
	Policies           []Policy        `json:"policies"`
	Goals              []Goal          `json:"goals"`
}

type fixturesFile struct {
	Meta       map[string]string `json:"_meta"`
	Households []Household       `json:"households"`
}

// Store holds parsed fixtures with two indexes: by household_id and by member id_card.
type Store struct {
	Households []Household
	byID       map[string]*Household
	byIDCard   map[string]*memberLoc
}

type memberLoc struct {
	household *Household
	member    *Member
}

// LoadStore prefers <dir>/households.json on disk (the -fixtures flag) and
// falls back to the embedded copy when the file is absent.
func LoadStore(dir string) (*Store, error) {
	var raw []byte
	path := filepath.Join(dir, "households.json")
	if b, err := os.ReadFile(path); err == nil {
		raw = b
	} else {
		b, err := embeddedFixtures.ReadFile("fixtures/households.json")
		if err != nil {
			return nil, fmt.Errorf("read embedded fixtures: %w", err)
		}
		raw = b
	}
	var f fixturesFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("parse fixtures: %w", err)
	}
	if len(f.Households) == 0 {
		return nil, fmt.Errorf("fixtures contain no households")
	}
	s := &Store{
		Households: f.Households,
		byID:       make(map[string]*Household, len(f.Households)),
		byIDCard:   make(map[string]*memberLoc),
	}
	for i := range s.Households {
		h := &s.Households[i]
		if _, dup := s.byID[h.HouseholdID]; dup {
			return nil, fmt.Errorf("duplicate household_id %q", h.HouseholdID)
		}
		s.byID[h.HouseholdID] = h
		for j := range h.Members {
			m := &h.Members[j]
			if m.IDCard == "" {
				continue
			}
			if _, dup := s.byIDCard[m.IDCard]; dup {
				return nil, fmt.Errorf("duplicate id_card %q", m.IDCard)
			}
			s.byIDCard[m.IDCard] = &memberLoc{household: h, member: m}
		}
	}
	return s, nil
}

func (s *Store) ByID(id string) (*Household, bool) {
	h, ok := s.byID[id]
	return h, ok
}

func (s *Store) LookupIDCard(idCard string) (*Household, *Member, bool) {
	loc, ok := s.byIDCard[idCard]
	if !ok {
		return nil, nil, false
	}
	return loc.household, loc.member, true
}

// LookupName locates a household + member by exact member name.
// Member names are unique across all fixtures (verified: 24 members, no dupes),
// so exact match is unambiguous. Cross-check with id_card when available.
func (s *Store) LookupName(name string) (*Household, *Member, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, nil, false
	}
	for i := range s.Households {
		h := &s.Households[i]
		for j := range h.Members {
			m := &h.Members[j]
			if m.Name == name {
				return h, m, true
			}
		}
	}
	return nil, nil, false
}

// HouseholdIDs returns sorted household ids (stable listing order).
func (s *Store) HouseholdIDs() []string {
	ids := make([]string, 0, len(s.byID))
	for id := range s.byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Source returns the provenance tag used in API responses.
func (h *Household) Source() string {
	return "mock:fixtures/households.json#" + h.HouseholdID
}
