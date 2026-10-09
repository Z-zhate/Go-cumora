package main

// Data model, fixture loading, derivation (matched_keywords / company_related),
// filtering and stats for the PR public-opinion mock service.

import (
	"embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

//go:embed fixtures/opinions.json fixtures/keywords.json fixtures/users.json
var embeddedFixtures embed.FS

// Closed enumerations. by_sentiment / by_risk / by_platform always emit every
// key below, even at count 0, so callers never have to distinguish "absent"
// from "zero".
var (
	allPlatforms    = []string{"weibo", "wechat", "zhihu", "douyin", "tieba", "xiaohongshu", "heimao", "news"}
	allSentiments   = []string{"negative", "neutral", "positive"}
	allRiskLevels   = []string{"high", "medium", "low"}
	allKeywordLevel = []string{"critical", "high", "medium"}
	allTrends       = []string{"rising", "falling", "stable"}
	allAuthorTypes  = []string{"koc", "kol", "media", "user"}
	allInfluences   = []string{"low", "medium", "high"}
	allRelations    = []string{"direct", "industry", "competitor", "none"}
)

// Opinion is one public-opinion record. MatchedKeywords and CompanyRelated are
// derived (never hand-written in the fixture) — see Store.recomputeLocked.
type Opinion struct {
	ID              string    `json:"id"`
	Title           string    `json:"title"`
	Summary         string    `json:"summary"`
	Content         string    `json:"content"`
	Source          Source    `json:"source"`
	Author          Author    `json:"author"`
	PublishedAt     time.Time `json:"published_at"`
	Sentiment       string    `json:"sentiment"`
	RiskLevel       string    `json:"risk_level"`
	Heat            int       `json:"heat"`
	Spread          Spread    `json:"spread"`
	Topics          []string  `json:"topics"`
	MatchedKeywords []string  `json:"matched_keywords"`
	CompanyTags     []string  `json:"company_tags"`
	CompanyRelation string    `json:"company_relation"`
	CompanyRelated  bool      `json:"company_related"`
	Links           []Link    `json:"links"`
}

type Source struct {
	Platform  string `json:"platform"`
	Site      string `json:"site"`
	Account   string `json:"account"`
	URL       string `json:"url"`
	Followers int    `json:"followers"`
}

type Author struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	Influence string `json:"influence"`
}

type Spread struct {
	Reposts  int    `json:"reposts"`
	Comments int    `json:"comments"`
	Likes    int    `json:"likes"`
	Trend    string `json:"trend"`
}

type Link struct {
	Platform string `json:"platform"`
	URL      string `json:"url"`
	Title    string `json:"title"`
}

// opinionDetail is the /api/opinions/{id} payload: the full record plus its
// topic-overlap neighbours.
type opinionDetail struct {
	*Opinion
	Related []*Opinion `json:"related"`
}

type Keyword struct {
	Word      string   `json:"word"`
	Level     string   `json:"level"`
	Platforms []string `json:"platforms"`
	Enabled   bool     `json:"enabled"`
}

type User struct {
	Username       string `json:"username"`
	PasswordSHA256 string `json:"password_sha256"`
	DisplayName    string `json:"display_name"`
	Role           string `json:"role"`
}

type Store struct {
	mu       sync.RWMutex
	company  string
	opinions []*Opinion
	byID     map[string]*Opinion
	keywords []*Keyword
}

func loadJSON(name string, dst any) error {
	raw, err := embeddedFixtures.ReadFile(name)
	if err != nil {
		return fmt.Errorf("read %s: %w", name, err)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("parse %s: %w", name, err)
	}
	return nil
}

// LoadStore loads the embedded fixtures, derives company_related from
// company_tags (exact match on company) and matched_keywords from the enabled
// keyword set.
func LoadStore(company string) (*Store, error) {
	var opinions []*Opinion
	if err := loadJSON("fixtures/opinions.json", &opinions); err != nil {
		return nil, err
	}
	var keywords []*Keyword
	if err := loadJSON("fixtures/keywords.json", &keywords); err != nil {
		return nil, err
	}
	s := &Store{
		company:  company,
		opinions: opinions,
		byID:     make(map[string]*Opinion, len(opinions)),
		keywords: keywords,
	}
	for _, o := range opinions {
		if o.Links == nil {
			o.Links = []Link{}
		}
		o.CompanyRelated = false
		for _, tag := range o.CompanyTags {
			if tag == company {
				o.CompanyRelated = true
				break
			}
		}
		s.byID[o.ID] = o
	}
	for _, k := range keywords {
		if k.Platforms == nil {
			k.Platforms = []string{}
		}
	}
	s.recomputeLocked()
	return s, nil
}

// recomputeLocked derives matched_keywords = (topics ∪ company_tags) ∩ enabled
// keyword set, emitted in the fixture's keyword order. company_tags must
// participate: the company name only ever appears there, so a keyword filter on
// the company name and matched_keywords stay one single source of truth.
func (s *Store) recomputeLocked() {
	words := make([]string, 0, len(s.keywords))
	for _, k := range s.keywords {
		if k.Enabled {
			words = append(words, k.Word)
		}
	}
	for _, o := range s.opinions {
		pool := make(map[string]bool, len(o.Topics)+len(o.CompanyTags))
		for _, t := range o.Topics {
			pool[t] = true
		}
		for _, t := range o.CompanyTags {
			pool[t] = true
		}
		matched := []string{}
		for _, w := range words {
			if pool[w] {
				matched = append(matched, w)
			}
		}
		o.MatchedKeywords = matched
	}
}

func (s *Store) Company() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.company
}

func (s *Store) Counts() (opinions int, keywords int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.opinions), len(s.keywords)
}

func (s *Store) ByID(id string) (*Opinion, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	o, ok := s.byID[id]
	return o, ok
}

// Query is a parsed /api/opinions filter set. Empty string fields mean "no
// filter". CompanyRelated uses a tri-state string so that `company_related=false`
// is distinguishable from "not supplied".
type Query struct {
	Keywords       []string
	Sentiment      string
	Platform       string
	RiskLevel      string
	CompanyRelated string
	Sort           string
	Since          dateBound
	Until          dateBound
}

// dateBound is a single range edge: either a full RFC3339 instant or a bare
// YYYY-MM-DD date compared against the record's own date.
type dateBound struct {
	at   *time.Time
	date string
}

func parseBound(raw string) (dateBound, bool) {
	if raw == "" {
		return dateBound{}, true
	}
	if len(raw) > len("2006-01-02") {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return dateBound{}, false
		}
		return dateBound{at: &t}, true
	}
	if _, err := time.Parse("2006-01-02", raw); err != nil {
		return dateBound{}, false
	}
	return dateBound{date: raw}, true
}

func (b dateBound) after(t time.Time) bool {
	if b.at != nil {
		return !t.Before(*b.at)
	}
	if b.date != "" {
		return t.Format("2006-01-02") >= b.date
	}
	return true
}

func (b dateBound) before(t time.Time) bool {
	if b.at != nil {
		return !t.After(*b.at)
	}
	if b.date != "" {
		return t.Format("2006-01-02") <= b.date
	}
	return true
}

func contains(list []string, v string) bool {
	for _, item := range list {
		if item == v {
			return true
		}
	}
	return false
}

func anyContains(list []string, v []string) bool {
	for _, w := range v {
		if contains(list, w) {
			return true
		}
	}
	return false
}

// Filter returns matching records, sorted (heat desc by default, ties broken by
// published_at desc so paging is deterministic).
func (s *Store) Filter(q Query) []*Opinion {
	s.mu.RLock()
	out := make([]*Opinion, 0, len(s.opinions))
	for _, o := range s.opinions {
		if len(q.Keywords) > 0 && !anyContains(o.MatchedKeywords, q.Keywords) {
			continue
		}
		if q.Sentiment != "" && o.Sentiment != q.Sentiment {
			continue
		}
		if q.Platform != "" && o.Source.Platform != q.Platform {
			continue
		}
		if q.RiskLevel != "" && o.RiskLevel != q.RiskLevel {
			continue
		}
		if q.CompanyRelated != "" && (o.CompanyRelated != (q.CompanyRelated == "true")) {
			continue
		}
		if !q.Since.after(o.PublishedAt) || !q.Until.before(o.PublishedAt) {
			continue
		}
		out = append(out, o)
	}
	s.mu.RUnlock()

	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if q.Sort == "time" {
			if !a.PublishedAt.Equal(b.PublishedAt) {
				return a.PublishedAt.After(b.PublishedAt)
			}
			return a.Heat > b.Heat
		}
		if a.Heat != b.Heat {
			return a.Heat > b.Heat
		}
		return a.PublishedAt.After(b.PublishedAt)
	})
	return out
}

// Related returns up to limit topic-overlap neighbours of id (self excluded),
// ranked by overlap count then heat.
func (s *Store) Related(id string, limit int) []*Opinion {
	s.mu.RLock()
	base, ok := s.byID[id]
	if !ok {
		s.mu.RUnlock()
		return []*Opinion{}
	}
	type cand struct {
		o       *Opinion
		overlap int
	}
	cands := []cand{}
	for _, o := range s.opinions {
		if o.ID == base.ID {
			continue
		}
		n := 0
		for _, t := range o.Topics {
			if contains(base.Topics, t) {
				n++
			}
		}
		if n > 0 {
			cands = append(cands, cand{o: o, overlap: n})
		}
	}
	s.mu.RUnlock()

	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].overlap != cands[j].overlap {
			return cands[i].overlap > cands[j].overlap
		}
		return cands[i].o.Heat > cands[j].o.Heat
	})
	out := []*Opinion{}
	for i, c := range cands {
		if i >= limit {
			break
		}
		out = append(out, c.o)
	}
	return out
}

// Alerts returns company-related high/medium risk records: rising first, then
// heat desc.
func (s *Store) Alerts() []*Opinion {
	s.mu.RLock()
	out := []*Opinion{}
	for _, o := range s.opinions {
		if !o.CompanyRelated {
			continue
		}
		if o.RiskLevel != "high" && o.RiskLevel != "medium" {
			continue
		}
		out = append(out, o)
	}
	s.mu.RUnlock()

	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := out[i].Spread.Trend == "rising", out[j].Spread.Trend == "rising"
		if ri != rj {
			return ri
		}
		return out[i].Heat > out[j].Heat
	})
	return out
}

type dayCount struct {
	Date     string `json:"date"`
	Count    int    `json:"count"`
	Negative int    `json:"negative"`
}

type wordCount struct {
	Word  string `json:"word"`
	Count int    `json:"count"`
}

type window struct {
	Since string `json:"since"`
	Until string `json:"until"`
}

type Stats struct {
	Total          int              `json:"total"`
	CompanyRelated int              `json:"company_related"`
	BySentiment    map[string]int   `json:"by_sentiment"`
	ByPlatform     map[string]int   `json:"by_platform"`
	ByRisk         map[string]int   `json:"by_risk"`
	ByDay          []dayCount       `json:"by_day"`
	TopKeywords    []wordCount      `json:"top_keywords"`
	Window         window           `json:"window"`
}

// Stats aggregates the whole corpus. Every enum key is present even at 0.
func (s *Store) Stats(topN int) Stats {
	s.mu.RLock()
	defer s.mu.RUnlock()

	st := Stats{
		Total:       len(s.opinions),
		BySentiment: map[string]int{},
		ByPlatform:  map[string]int{},
		ByRisk:      map[string]int{},
		ByDay:       []dayCount{},
		TopKeywords: []wordCount{},
	}
	for _, k := range allSentiments {
		st.BySentiment[k] = 0
	}
	for _, k := range allPlatforms {
		st.ByPlatform[k] = 0
	}
	for _, k := range allRiskLevels {
		st.ByRisk[k] = 0
	}

	days := map[string]*dayCount{}
	order := []string{}
	kwFreq := map[string]int{}
	var earliest time.Time
	for i, o := range s.opinions {
		if o.CompanyRelated {
			st.CompanyRelated++
		}
		st.BySentiment[o.Sentiment]++
		st.ByPlatform[o.Source.Platform]++
		st.ByRisk[o.RiskLevel]++
		date := o.PublishedAt.Format("2006-01-02")
		d, ok := days[date]
		if !ok {
			d = &dayCount{Date: date}
			days[date] = d
			order = append(order, date)
		}
		d.Count++
		if o.Sentiment == "negative" {
			d.Negative++
		}
		for _, w := range o.MatchedKeywords {
			kwFreq[w]++
		}
		if i == 0 || o.PublishedAt.Before(earliest) {
			earliest = o.PublishedAt
		}
	}
	sort.Strings(order)
	for _, date := range order {
		st.ByDay = append(st.ByDay, *days[date])
	}

	// Top keywords ranked by frequency, ties broken by fixture declaration order
	// so the output is stable across runs.
	for _, k := range s.keywords {
		if n, ok := kwFreq[k.Word]; ok && n > 0 {
			st.TopKeywords = append(st.TopKeywords, wordCount{Word: k.Word, Count: n})
		}
	}
	sort.SliceStable(st.TopKeywords, func(i, j int) bool {
		return st.TopKeywords[i].Count > st.TopKeywords[j].Count
	})
	if topN >= 0 && len(st.TopKeywords) > topN {
		st.TopKeywords = st.TopKeywords[:topN]
	}

	st.Window = window{Until: time.Now().Format(time.RFC3339)}
	if !earliest.IsZero() {
		st.Window.Since = earliest.Format(time.RFC3339)
	}
	return st
}

func (s *Store) Keywords() []Keyword {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Keyword, 0, len(s.keywords))
	for _, k := range s.keywords {
		out = append(out, *k)
	}
	return out
}

// UpsertKeyword adds or overwrites a monitored keyword. created reports 201 vs
// 200. Mutations are in-memory only — a restart returns to the fixture set.
func (s *Store) UpsertKeyword(k Keyword) (Keyword, bool) {
	if k.Platforms == nil {
		k.Platforms = []string{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, cur := range s.keywords {
		if cur.Word == k.Word {
			cur.Level = k.Level
			cur.Platforms = k.Platforms
			cur.Enabled = k.Enabled
			s.recomputeLocked()
			return *cur, false
		}
	}
	added := &Keyword{Word: k.Word, Level: k.Level, Platforms: k.Platforms, Enabled: k.Enabled}
	s.keywords = append(s.keywords, added)
	s.recomputeLocked()
	return *added, true
}

func (s *Store) DeleteKeyword(word string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, k := range s.keywords {
		if k.Word == word {
			s.keywords = append(s.keywords[:i:i], s.keywords[i+1:]...)
			s.recomputeLocked()
			return true
		}
	}
	return false
}

func (s *Store) Users() ([]*User, error) {
	var users []*User
	if err := loadJSON("fixtures/users.json", &users); err != nil {
		return nil, err
	}
	return users, nil
}

// Validators shared by the handlers.
func validEnum(v string, allowed []string) bool { return contains(allowed, v) }

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
