// Agent document edits (rooms.ts applyAgentEdit parity): image insert
// with anchored/absolute placement, image delete by src/substring/alt,
// block replace by anchor, and plain text replace. Operates on the
// room's live ygo Doc via the 'default' XmlFragment — the same
// surface the Tiptap binding renders.
package document

import (
	"context"
	"fmt"
	"strings"

	ygo "github.com/Deln0r/ygo"
)

// ImagePlacement mirrors AgentImagePlacement: one of start/end
// (absolute) or replace/after/before (anchored).
type ImagePlacement struct {
	Mode       string // start | end | replace | after | before
	AnchorText string // required for anchored modes
}

// IsAnchored reports whether the placement needs an anchor hit.
func (p ImagePlacement) IsAnchored() bool {
	return p.Mode == "replace" || p.Mode == "after" || p.Mode == "before"
}

// ImageDeleteMatch mirrors AgentImageDeleteMatch.
type ImageDeleteMatch struct {
	By        string // src | src-contains | alt
	Src       string
	Substring string
	Alt       string
}
type AgentEditOp struct {
	Kind string // image | imageDelete | replaceBlock | replace | append | prepend
	// image
	Src       string
	Alt       string
	Placement ImagePlacement
	// imageDelete
	Match ImageDeleteMatch
	// replaceBlock / replace
	AnchorText string
	Find       string
	Replace    string
	Text       string
	// append / prepend
	At string // "start" | "end" (append uses At as the side; prepend forces start)
}

// AgentEditResult mirrors the Node return shape.
type AgentEditResult struct {
	Replaced       int
	ImagePlaced    string // absolute | anchor | anchor-missed | "" (none)
	ImagesDeleted  int
	BlocksReplaced int
}

// ApplyAgentEdit applies ops inside one write transaction on the
// room's default XmlFragment, mirroring rooms.ts applyAgentEdit
// semantics (anchor-miss on image = NO fallback, error surfaced to
// the CLI; image delete walks nested containers).
func (m *Manager) ApplyAgentEdit(ctx context.Context, documentID string, agentID string, ops []AgentEditOp) (*AgentEditResult, error) {
	_ = ctx
	room, err := m.GetOrCreate(ctx, documentID)
	if err != nil {
		return nil, err
	}
	room.mu.Lock()
	d := room.doc
	room.mu.Unlock()

	res := &AgentEditResult{}
	frag := ygo.NewXmlFragment(d, "default")
	txn := d.WriteTxn()
	defer txn.Commit()
	for _, op := range ops {
		switch op.Kind {
		case "append":
			// Tiptap-style block: wrap a paragraph element around the
			// text so anchored image lookup (inlineText walks elements)
			// can find the anchor.
			p := frag.InsertXmlElement(txn, frag.Length(), "paragraph")
			t := p.InsertXmlText(txn, 0)
			t.Insert(txn, 0, op.Text)
		case "prepend":
			p := frag.InsertXmlElement(txn, 0, "paragraph")
			t := p.InsertXmlText(txn, 0)
			t.Insert(txn, 0, op.Text)
		case "image":
			img := frag.InsertXmlElement(txn, frag.Length(), "image")
			img.SetAttribute(txn, "src", op.Src)
			if op.Alt != "" {
				img.SetAttribute(txn, "alt", op.Alt)
			}
			p := op.Placement
			if p.IsAnchored() {
				hit, idx := findFirstBlockContaining(frag, p.AnchorText)
				if hit == nil {
					// NO fallback — anchor-miss is a hard error the CLI
					// surfaces (duplicate-image prevention).
					res.ImagePlaced = "anchor-missed"
					continue
				}
				switch p.Mode {
				case "replace":
					frag.Delete(txn, idx, 1)
					frag.InsertXmlElement(txn, idx, "image")
					newImg, _ := frag.Get(idx).(*ygo.XmlElement)
					if newImg != nil {
						newImg.SetAttribute(txn, "src", op.Src)
						if op.Alt != "" {
							newImg.SetAttribute(txn, "alt", op.Alt)
						}
					}
				case "after":
					frag.InsertXmlElement(txn, idx+1, "image")
					newImg, _ := frag.Get(idx + 1).(*ygo.XmlElement)
					if newImg != nil {
						newImg.SetAttribute(txn, "src", op.Src)
						if op.Alt != "" {
							newImg.SetAttribute(txn, "alt", op.Alt)
						}
					}
				case "before":
					frag.InsertXmlElement(txn, idx, "image")
					newImg, _ := frag.Get(idx).(*ygo.XmlElement)
					if newImg != nil {
						newImg.SetAttribute(txn, "src", op.Src)
						if op.Alt != "" {
							newImg.SetAttribute(txn, "alt", op.Alt)
						}
					}
				}
				res.ImagePlaced = "anchor"
			} else {
				// Absolute placement: the tail insert already happened;
				// for start, move it to index 0.
				if p.Mode == "start" {
					// Remove from end, insert at 0.
					frag.Delete(txn, frag.Length()-1, 1)
					frag.InsertXmlElement(txn, 0, "image")
					newImg, _ := frag.Get(0).(*ygo.XmlElement)
					if newImg != nil {
						newImg.SetAttribute(txn, "src", op.Src)
						if op.Alt != "" {
							newImg.SetAttribute(txn, "alt", op.Alt)
						}
					}
				}
				res.ImagePlaced = "absolute"
			}
		case "imageDelete":
			matches := collectImageBlocks(frag, op.Match)
			// Delete descending by index to keep indices stable.
			for i := len(matches) - 1; i >= 0; i-- {
				frag.Delete(txn, uint64(matches[i]), 1)
				res.ImagesDeleted++
			}
		case "replaceBlock":
			hit, idx := findFirstBlockContaining(frag, op.AnchorText)
			if hit != nil {
				frag.Delete(txn, idx, 1)
				txt := frag.InsertXmlText(txn, idx)
				txt.Insert(txn, 0, op.Text)
				res.BlocksReplaced++
			}
		case "replace":
			// In-place splice on the first text node containing Find —
			// the node may be a bare fragment child OR a text run inside
			// a paragraph element (rooms.ts replace is structure-blind:
			// "text only, cannot change block structure").
			replaced := false
			frag.Range(func(idx uint64, child any) bool {
				var texts []*ygo.XmlText
				switch n := child.(type) {
				case *ygo.XmlText:
					texts = append(texts, n)
				case *ygo.XmlElement:
					texts = collectXmlTexts(n)
				}
				for _, tx := range texts {
					s := tx.String()
					at := strings.Index(s, op.Find)
					if at < 0 {
						continue
					}
					tx.Delete(txn, uint64(at), uint64(len(op.Find)))
					if op.Replace != "" {
						tx.Insert(txn, uint64(at), op.Replace)
					}
					res.Replaced++
					replaced = true
					return false
				}
				return true
			})
			if !replaced {
				continue
			}
		}
	}
	txn.Commit()

	// Persist + fan out the edit as a room update event (ApplyLocal
	// parity). Without this the agent's mutation lives only in the
	// in-memory Y.Doc: a cold load (server restart, another process) sees
	// an empty document. Serialized under room.mu so the diff boundary
	// stays disjoint from concurrent room.apply calls.
	room.mu.Lock()
	diff, diffErr := ygo.EncodeDiff(d, room.lastSV)
	if diffErr == nil {
		room.lastSV = ygo.EncodeStateVector(d)
	}
	subs := make([]*Subscriber, 0, len(room.subs))
	for s := range room.subs {
		subs = append(subs, s)
	}
	room.mu.Unlock()
	if diffErr != nil {
		return nil, fmt.Errorf("document: encode agent edit diff: %w", diffErr)
	}
	originID := "agent-edit:" + agentID
	for _, s := range subs {
		if s.OnUpdate != nil {
			s.OnUpdate(diff, originID)
		}
	}
	// Synchronous persist: the CLI answers "posted" only after the edit
	// is durable in the update log (ApplyLocal is async because it rides
	// the WS hot path; agent edits are command-shaped). Compaction stays
	// fire-and-forget.
	if m.pool != nil && len(diff) > 0 {
		if err := m.persistUpdate(ctx, room, agentID, diff); err != nil {
			return nil, fmt.Errorf("document: persist agent edit: %w", err)
		}
		go m.maybeCompact(context.WithoutCancel(ctx), room)
	}
	return res, nil
}

// findFirstBlockContaining mirrors rooms.ts findFirstBlockContaining:
// the first XmlElement child whose inline text contains needle.
func findFirstBlockContaining(frag *ygo.XmlFragment, needle string) (*ygo.XmlElement, uint64) {
	var found *ygo.XmlElement
	var foundIdx uint64
	frag.Range(func(idx uint64, child any) bool {
		el, ok := child.(*ygo.XmlElement)
		if !ok {
			return true
		}
		if strings.Contains(inlineText(el), needle) {
			found = el
			foundIdx = idx
			return false
		}
		return true
	})
	return found, foundIdx
}

// inlineText concatenates all XmlText descendants (rooms.ts inlineText).
func inlineText(el *ygo.XmlElement) string {
	var b strings.Builder
	el.Range(func(_ uint64, child any) bool {
		switch c := child.(type) {
		case *ygo.XmlText:
			b.WriteString(c.String())
		case *ygo.XmlElement:
			b.WriteString(inlineText(c))
		}
		return true
	})
	return b.String()
}

// collectImageBlocks returns descending fragment indices of image
// elements matching the criterion (recursing through containers).
func collectImageBlocks(frag *ygo.XmlFragment, m ImageDeleteMatch) []int {
	var out []int
	frag.Range(func(idx uint64, child any) bool {
		el, ok := child.(*ygo.XmlElement)
		if !ok {
			return true
		}
		if el.NodeName() == "image" {
			src, _ := el.GetAttribute("src")
			alt, _ := el.GetAttribute("alt")
			switch m.By {
			case "src":
				if src == m.Src {
					out = append(out, int(idx))
				}
			case "src-contains":
				if strings.Contains(src, m.Substring) {
					out = append(out, int(idx))
				}
			case "alt":
				if alt == m.Alt {
					out = append(out, int(idx))
				}
			}
		} else {
			// Recurse into container blocks (blockquote / list).
			out = append(out, collectNestedImages(el, m)...)
		}
		return true
	})
	// Sort descending.
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j] > out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func collectNestedImages(el *ygo.XmlElement, m ImageDeleteMatch) []int {
	var out []int
	el.Range(func(idx uint64, child any) bool {
		c, ok := child.(*ygo.XmlElement)
		if !ok {
			return true
		}
		if c.NodeName() == "image" {
			src, _ := c.GetAttribute("src")
			alt, _ := c.GetAttribute("alt")
			switch m.By {
			case "src":
				if src == m.Src {
					out = append(out, int(idx))
				}
			case "src-contains":
				if strings.Contains(src, m.Substring) {
					out = append(out, int(idx))
				}
			case "alt":
				if alt == m.Alt {
					out = append(out, int(idx))
				}
			}
		}
		return true
	})
	return out
}

// findTextContaining returns the child index of the first XmlText
// whose content contains needle, or -1.
func findTextContaining(frag *ygo.XmlFragment, needle string) int {
	found := -1
	frag.Range(func(idx uint64, child any) bool {
		if t, ok := child.(*ygo.XmlText); ok && strings.Contains(t.String(), needle) {
			found = int(idx)
			return false
		}
		return true
	})
	return found
}

// collectXmlTexts gathers every XmlText descendant of an element
// (depth-first), so replace can splice text nested inside paragraphs.
func collectXmlTexts(el *ygo.XmlElement) []*ygo.XmlText {
	var out []*ygo.XmlText
	var walk func(n any)
	walk = func(n any) {
		switch node := n.(type) {
		case *ygo.XmlText:
			out = append(out, node)
		case *ygo.XmlElement:
			node.Range(func(_ uint64, child any) bool {
				walk(child)
				return true
			})
		}
	}
	el.Range(func(_ uint64, child any) bool {
		walk(child)
		return true
	})
	return out
}
