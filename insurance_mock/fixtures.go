package main

// Data model + loading for the product mock service (50 fictional products,
// insurers prefixed 示例-). All data embedded from fixtures/products.json.

import (
	"embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

//go:embed fixtures/products.json
var embeddedFixtures embed.FS

type UnderwritingRule struct {
	Match      string `json:"match"`
	Conclusion string `json:"conclusion"`
	Note       string `json:"note"`
}

type RecommendsFor struct {
	GapType string `json:"gap_type"` // ci | medical | life | accident | savings-*
}

type ClauseRef struct {
	ClauseID string `json:"clause_id"`
}

type Suitability struct {
	IncomeRange string `json:"income_range"`
	FamilyStage string `json:"family_stage"`
}

// Product is the unified shape for insurance and financial mock products;
// fields absent for a kind are omitted from JSON.
type Product struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Insurer     string   `json:"insurer,omitempty"` // insurance products
	Issuer      string   `json:"issuer,omitempty"`  // financial products
	Category    string   `json:"category"`
	Tags        []string `json:"tags"`
	Description string   `json:"description"`

	MinAge            *int               `json:"min_age,omitempty"`
	MaxAge            *int               `json:"max_age,omitempty"`
	WaitingPeriodDays *int               `json:"waiting_period_days,omitempty"`
	HealthNotice      bool               `json:"health_notice,omitempty"`
	CoveragePeriod    string             `json:"coverage_period,omitempty"`
	PaymentYears      *int               `json:"payment_years,omitempty"`
	BaseRatePerK      map[string]float64 `json:"base_rate_per_k,omitempty"`   // 每千元保额/年（元）
	AnnualFeeByAge    map[string]float64 `json:"annual_fee_by_age,omitempty"` // 百万医疗固定年费
	SumAssured        float64            `json:"sum_assured,omitempty"`       // 百万医疗统一 200 万
	GuaranteedRate    float64            `json:"guaranteed_rate,omitempty"`   // 增额终身寿 0.025 / 年金 0.028

	Exclusions        []string           `json:"exclusions,omitempty"`
	ClauseRefs        []ClauseRef        `json:"clause_refs,omitempty"`
	Suitability       *Suitability       `json:"suitability,omitempty"`
	UnderwritingRules []UnderwritingRule `json:"underwriting_rules,omitempty"`
	RecommendsFor     *RecommendsFor     `json:"recommends_for,omitempty"`
	SuitableGoals     []string           `json:"suitable_goals,omitempty"`

	RiskLevel       string  `json:"risk_level,omitempty"` // R1-R3 (financial)
	AmountMin       float64 `json:"amount_min,omitempty"`
	Term            string  `json:"term,omitempty"`
	BenchmarkReturn string  `json:"benchmark_return,omitempty"`
	Liquidity       string  `json:"liquidity,omitempty"`
}

func (p *Product) IsSavings() bool {
	return p.Category == "增额终身寿" || p.Category == "年金"
}

// IssuerName returns insurer or issuer, whichever is set.
func (p *Product) IssuerName() string {
	if p.Insurer != "" {
		return p.Insurer
	}
	return p.Issuer
}

// searchable concatenates the fields matched by query=?q= (case-insensitive).
func (p *Product) searchable() string {
	return strings.ToLower(p.Name + " " + p.Category + " " + strings.Join(p.Tags, " ") + " " + p.Description)
}

type productsFile struct {
	Meta     map[string]string `json:"_meta"`
	Products []Product         `json:"products"`
}

type Store struct {
	Products []Product
	byID     map[string]*Product
}

func LoadStore() (*Store, error) {
	raw, err := embeddedFixtures.ReadFile("fixtures/products.json")
	if err != nil {
		return nil, fmt.Errorf("read embedded fixtures: %w", err)
	}
	var f productsFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("parse fixtures: %w", err)
	}
	s := &Store{Products: f.Products, byID: make(map[string]*Product, len(f.Products))}
	for i := range s.Products {
		p := &s.Products[i]
		if _, dup := s.byID[p.ID]; dup {
			return nil, fmt.Errorf("duplicate product id %q", p.ID)
		}
		s.byID[p.ID] = p
	}
	if len(s.Products) != 50 {
		return nil, fmt.Errorf("expected exactly 50 products, got %d", len(s.Products))
	}
	return s, nil
}

func (s *Store) ByID(id string) (*Product, bool) {
	p, ok := s.byID[id]
	return p, ok
}

// Filter mirrors the plan: query = case-insensitive substring over
// name+category+tags+description; category/insurer = exact match.
func (s *Store) Filter(query, category, insurer string) []*Product {
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]*Product, 0, len(s.Products))
	for i := range s.Products {
		p := &s.Products[i]
		if category != "" && p.Category != category {
			continue
		}
		if insurer != "" && p.IssuerName() != insurer {
			continue
		}
		if q != "" && !strings.Contains(p.searchable(), q) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// Summary is the list-view projection of a product.
type Summary struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Category    string   `json:"category"`
	Issuer      string   `json:"issuer"`
	Tags        []string `json:"tags"`
	Description string   `json:"description"`
	RiskLevel   string   `json:"risk_level,omitempty"`
}

func ToSummary(p *Product) Summary {
	tags := p.Tags
	if tags == nil {
		tags = []string{}
	}
	return Summary{
		ID: p.ID, Name: p.Name, Category: p.Category, Issuer: p.IssuerName(),
		Tags: tags, Description: p.Description, RiskLevel: p.RiskLevel,
	}
}

func sortedIDs(s *Store) []string {
	ids := make([]string, 0, len(s.byID))
	for id := range s.byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
