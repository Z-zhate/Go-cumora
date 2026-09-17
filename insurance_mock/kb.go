package main

// Knowledge-base entries (条款要点/核保口径/理赔要点/保全/利益口径) for the
// mock products. Recommendation reasons must cite KB ids instead of memory.

import (
	"embed"
	"encoding/json"
	"fmt"
	"strings"
)

//go:embed fixtures/kb.json
var embeddedKB embed.FS

type KBEntry struct {
	ID        string   `json:"id"`
	ProductID string   `json:"product_id"` // GENERAL = 跨产品通用
	Insurer   string   `json:"insurer"`
	Type      string   `json:"type"` // 条款要点 | 核保口径 | 理赔要点 | 保全要点 | 利益口径
	Title     string   `json:"title"`
	Content   string   `json:"content"`
	Tags      []string `json:"tags"`

	searchable string
}

type kbFile struct {
	Meta    map[string]string `json:"_meta"`
	Entries []KBEntry         `json:"entries"`
}

var kbEntries []KBEntry

func LoadKB() error {
	raw, err := embeddedKB.ReadFile("fixtures/kb.json")
	if err != nil {
		return fmt.Errorf("read embedded kb: %w", err)
	}
	var f kbFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return fmt.Errorf("parse kb: %w", err)
	}
	for i := range f.Entries {
		e := &f.Entries[i]
		e.searchable = strings.ToLower(e.Title + " " + e.Content + " " + strings.Join(e.Tags, " ") + " " + e.Type)
	}
	kbEntries = f.Entries
	return nil
}

// FilterKB: product_id/type 精确匹配；q 为 title+content+tags 的不敏感子串。
// product_id 同时匹配 KB 的 product_id 与 GENERAL 通用条目（除非 includeGeneral=false 场景）。
func FilterKB(productID, kbType, q string, includeGeneral bool) []*KBEntry {
	q = strings.ToLower(strings.TrimSpace(q))
	out := make([]*KBEntry, 0, 4)
	for i := range kbEntries {
		e := &kbEntries[i]
		if productID != "" && e.ProductID != productID {
			if !(includeGeneral && e.ProductID == "GENERAL") {
				continue
			}
		}
		if kbType != "" && e.Type != kbType {
			continue
		}
		if q != "" && !strings.Contains(e.searchable, q) {
			continue
		}
		out = append(out, e)
	}
	return out
}
