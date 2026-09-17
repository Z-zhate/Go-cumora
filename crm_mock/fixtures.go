package main

// Data model + search for the CRM communication-record mock service.
// Records simulate past 客服/销售/工作人员 ↔ finance_mock household member
// conversations, with deliberately designed confirmations, discrepancies and
// unfiled clues for AI mining.

import (
	"embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

//go:embed fixtures/interactions.json
var embeddedFixtures embed.FS

type Turn struct {
	Speaker string `json:"speaker"`
	Text    string `json:"text"`
}

type RecommendationMade struct {
	ProductID        string  `json:"product_id"`
	ProductName      string  `json:"product_name"`
	Category         string  `json:"category"`
	SumAssured       float64 `json:"sum_assured"`
	AnnualPremium    float64 `json:"annual_premium"`
	CustomerReaction string  `json:"customer_reaction"`
}

type FollowUp struct {
	PromisedAt string `json:"promised_at"`
	Note       string `json:"note"`
}

type Interaction struct {
	ID                  string               `json:"id"`
	HouseholdID         string               `json:"household_id"`
	MemberName          string               `json:"member_name"`
	IDCard              string               `json:"id_card"`
	Channel             string               `json:"channel"` // 电话|微信|面谈|邮件
	Direction           string               `json:"direction"`
	StaffName           string               `json:"staff_name"`
	StaffRole           string               `json:"staff_role"`
	OccurredAt          string               `json:"occurred_at"`
	DurationMin         int                  `json:"duration_min"`
	Topic               string               `json:"topic"`
	Summary             string               `json:"summary"`
	Transcript          []Turn               `json:"transcript"`
	RecommendationsMade []RecommendationMade `json:"recommendations_made"`
	CustomerMentions    map[string][]string  `json:"customer_mentions"` // family/income/assets/liabilities/health/plans
	FollowUp            FollowUp             `json:"follow_up"`
	Tags                []string             `json:"tags"`

	searchable string
}

// buildSearchable precomputes the case-folded haystack: summary + topic +
// transcript + mentions + tags + recommendation names.
func (in *Interaction) buildSearchable() {
	var b strings.Builder
	b.WriteString(strings.ToLower(in.Topic))
	b.WriteByte(' ')
	b.WriteString(strings.ToLower(in.Summary))
	b.WriteByte(' ')
	for _, t := range in.Transcript {
		b.WriteString(strings.ToLower(t.Text))
		b.WriteByte(' ')
	}
	for k, vals := range in.CustomerMentions {
		b.WriteString(strings.ToLower(k))
		b.WriteByte(' ')
		for _, v := range vals {
			b.WriteString(strings.ToLower(v))
			b.WriteByte(' ')
		}
	}
	for _, t := range in.Tags {
		b.WriteString(strings.ToLower(t))
		b.WriteByte(' ')
	}
	for _, r := range in.RecommendationsMade {
		b.WriteString(strings.ToLower(r.ProductName))
		b.WriteByte(' ')
		b.WriteString(strings.ToLower(r.Category))
		b.WriteByte(' ')
		b.WriteString(strings.ToLower(r.CustomerReaction))
		b.WriteByte(' ')
	}
	in.searchable = b.String()
}

type fixturesFile struct {
	Meta         map[string]string `json:"_meta"`
	Interactions []Interaction     `json:"interactions"`
}

type Store struct {
	Interactions []Interaction
	byID         map[string]*Interaction
}

func LoadStore() (*Store, error) {
	raw, err := embeddedFixtures.ReadFile("fixtures/interactions.json")
	if err != nil {
		return nil, fmt.Errorf("read embedded fixtures: %w", err)
	}
	var f fixturesFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("parse fixtures: %w", err)
	}
	s := &Store{Interactions: f.Interactions, byID: make(map[string]*Interaction, len(f.Interactions))}
	for i := range s.Interactions {
		in := &s.Interactions[i]
		in.buildSearchable()
		if _, dup := s.byID[in.ID]; dup {
			return nil, fmt.Errorf("duplicate interaction id %q", in.ID)
		}
		s.byID[in.ID] = in
	}
	return s, nil
}

func (s *Store) ByID(id string) (*Interaction, bool) {
	in, ok := s.byID[id]
	return in, ok
}

// Filter supports combining person filters (household_id / id_card /
// member substring / staff / channel) with a keyword q, plus date range on
// occurred_at (date prefix compare, "YYYY-MM-DD").
func (s *Store) Filter(householdID, idCard, member, channel, staff, q, from, to string) []*Interaction {
	q = strings.ToLower(strings.TrimSpace(q))
	member = strings.TrimSpace(member)
	out := make([]*Interaction, 0, 8)
	for i := range s.Interactions {
		in := &s.Interactions[i]
		if householdID != "" && in.HouseholdID != householdID {
			continue
		}
		if idCard != "" && in.IDCard != idCard {
			continue
		}
		if member != "" && !strings.Contains(in.MemberName, member) {
			continue
		}
		if channel != "" && in.Channel != channel {
			continue
		}
		if staff != "" && !strings.Contains(in.StaffName, staff) {
			continue
		}
		if from != "" && in.OccurredAt < from {
			continue
		}
		if to != "" && in.OccurredAt[:10] > to {
			continue
		}
		if q != "" && !strings.Contains(in.searchable, q) {
			continue
		}
		out = append(out, in)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OccurredAt < out[j].OccurredAt })
	return out
}

// Timeline returns one household's interactions oldest-first plus stats used
// for "下一步沟通" reasoning.
type Timeline struct {
	HouseholdID   string         `json:"household_id"`
	Total         int            `json:"total"`
	FirstContact  string         `json:"first_contact"`
	LastContact   string         `json:"last_contact"`
	OpenFollowUps []OpenFollowUp `json:"open_follow_ups"`
	Channels      map[string]int `json:"channels"`
	Interactions  []*Interaction `json:"interactions"`
}

type OpenFollowUp struct {
	InteractionID string `json:"interaction_id"`
	PromisedAt    string `json:"promised_at"`
	Note          string `json:"note"`
}

func (s *Store) Timeline(householdID string) *Timeline {
	items := s.Filter(householdID, "", "", "", "", "", "", "")
	tl := &Timeline{
		HouseholdID:   householdID,
		Total:         len(items),
		Channels:      map[string]int{},
		Interactions:  items,
		OpenFollowUps: []OpenFollowUp{},
	}
	for _, in := range items {
		tl.Channels[in.Channel]++
		if tl.FirstContact == "" || in.OccurredAt < tl.FirstContact {
			tl.FirstContact = in.OccurredAt
		}
		if in.OccurredAt > tl.LastContact {
			tl.LastContact = in.OccurredAt
		}
		if in.FollowUp.PromisedAt != "" {
			tl.OpenFollowUps = append(tl.OpenFollowUps, OpenFollowUp{
				InteractionID: in.ID, PromisedAt: in.FollowUp.PromisedAt, Note: in.FollowUp.Note,
			})
		}
	}
	if tl.Channels == nil {
		tl.Channels = map[string]int{}
	}
	return tl
}
