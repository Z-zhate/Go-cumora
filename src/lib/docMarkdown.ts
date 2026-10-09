/**
 * Serialize a collaborative document's `XmlFragment('default')` back into
 * markdown text, so the read-only viewer can render it as rich content.
 *
 * Why this exists: agent writes go through the Go runtime, which stores the
 * markdown the agent authored as *source text*, not rich nodes. `doc create`
 * appends one `paragraph` per input line (`server-go/internal/agent/doc.go`);
 * `doc append` stores the whole multi-line payload in a single `paragraph`
 * (with embedded newlines, which TipTap later normalizes to `hardBreak`).
 * Either way the fragment holds markdown source, so re-joining it into
 * renderable markdown has to reconstruct block boundaries:
 *
 *   - `\n` only → a line directly followed by `---` is parsed as a setext H2
 *     and the `<hr>` disappears (GFM).
 *   - `\n\n` only → GFM tables break apart, and tight lists turn loose.
 *
 * So lines are the unit here: consecutive lines of the same line-oriented
 * kind (table rows, list items, fenced code) are joined with a single `\n`;
 * every other pair gets `\n\n`. A `---` line classifies as plain text, so the
 * blank line before it is always emitted and the setext misparse is
 * impossible.
 *
 * This is a reader-side view helper only — the write path is untouched, and
 * pre-existing source-form documents are not rewritten.
 */
import * as Y from 'yjs'

const TABLE_ROW = /^\s{0,3}\|/
const TABLE_SEP = /^\s{0,3}\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$/
const LIST_ITEM = /^\s{0,3}([-*+]|\d+[.)])\s+/
const FENCE = /^\s*(```|~~~)/

type LineKind = 'table' | 'list' | 'fence' | null

/** Classify a markdown source line by the syntax that only reads correctly
 *  when its neighbours are glued directly underneath it. `null` means the
 *  line starts a fresh block and must be preceded by a blank line. */
function lineKind(line: string): LineKind {
  if (FENCE.test(line)) return 'fence'
  if (TABLE_ROW.test(line) || TABLE_SEP.test(line)) return 'table'
  if (LIST_ITEM.test(line)) return 'list'
  return null
}

/** Flatten an element's inline content into markdown source lines:
 *  concatenate every descendant `XmlText`, turning TipTap's `hardBreak` into
 *  a newline. Rich block nodes (heading / table / list…) written by the Node
 *  path are not round-tripped back into markdown, so they degrade to their
 *  text — acceptable until writing switches over to rich nodes. */
function elementText(el: Y.XmlElement): string {
  let out = ''
  for (let i = 0; i < el.length; i++) {
    const child = el.get(i) as Y.AbstractType<unknown>
    if (child instanceof Y.XmlElement) {
      out += child.nodeName === 'hardBreak' ? '\n' : elementText(child)
    } else if (child instanceof Y.XmlText) {
      out += child.toString()
    }
  }
  return out
}

/** Serialize the contents of a document Y.Doc into renderable markdown. */
export function docToMarkdown(doc: Y.Doc): string {
  const frag = doc.getXmlFragment('default')
  const lines: string[] = []
  for (let i = 0; i < frag.length; i++) {
    const child = frag.get(i) as Y.AbstractType<unknown>
    const text = child instanceof Y.XmlElement
      ? elementText(child)
      : child instanceof Y.XmlText
        ? child.toString()
        : ''
    for (const line of text.split('\n')) {
      if (line.trim() !== '') lines.push(line)
    }
  }

  let out = ''
  let inFence = false
  let prevKind: LineKind = null
  for (const line of lines) {
    // Inside a fence every line belongs to the code block regardless of how
    // it looks — a `- item` or `| row |` in code must not start a list/table.
    const kind: LineKind = inFence ? 'fence' : lineKind(line)
    if (out !== '') out += kind !== null && kind === prevKind ? '\n' : '\n\n'
    out += line
    if (kind === 'fence') inFence = !inFence
    prevKind = kind
  }
  return out.trimEnd()
}
