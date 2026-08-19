// gen-fixtures.mjs generates wire-compatibility fixtures with the real
// yjs@13.6.30 (the version the frontend pins):
//
//   1. a Tiptap-style editing trace on the default XmlFragment
//      (paragraph elements + formatted XmlText children)
//   2. an agent-path editing trace on the top-level Y.Text 'content'
//
// Each incremental update (as yjs emits on doc.on('update')) is written
// to fixtures/<name>-<n>.bin; the final full state and the rendered text
// go into fixtures/manifest.json. The Go side (cmd/ygo-replay) applies
// the same byte stream to ygo and compares EncodeStateAsUpdate.
import * as Y from 'yjs'
import { writeFileSync, mkdirSync, readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const here = dirname(fileURLToPath(import.meta.url))
const outDir = join(here, 'gen')
mkdirSync(outDir, { recursive: true })

/** Capture update events + final state for one trace. */
function trace(name, build) {
  const doc = new Y.Doc()
  const updates = []
  doc.on('update', (update) => updates.push(update))
  const text = build(doc)
  const finalState = Y.encodeStateAsUpdate(doc)
  const bytes = {
    updates: updates.map((u) => Buffer.from(u)),
    finalState: Buffer.from(finalState),
  }
  updates.forEach((u, i) => {
    writeFileSync(join(outDir, `${name}-${i + 1}.bin`), Buffer.from(u))
  })
  writeFileSync(join(outDir, `${name}-final.bin`), Buffer.from(finalState))
  return {
    name,
    updateCount: updates.length,
    updates: updates.map((u) => Buffer.from(u).toString('hex')),
    finalStateHex: Buffer.from(finalState).toString('hex'),
    expectedText: text,
  }
}

// ---- Fixture 1: Tiptap-style XmlFragment 'default' --------------------
const fragTrace = trace('tiptap-frag', (doc) => {
  const frag = doc.getXmlFragment('default')

  // edit 1: first paragraph
  let p = new Y.XmlElement('paragraph')
  let t = new Y.XmlText()
  t.insert(0, 'hello world')
  p.insert(0, [t])
  frag.insert(0, [p])

  // edit 2: second paragraph with a bold run
  p = new Y.XmlElement('paragraph')
  t = new Y.XmlText()
  t.insert(0, 'bold text here')
  t.format(0, 4, { bold: true })
  p.insert(0, [t])
  frag.insert(1, [p])

  // edit 3: delete "world" from paragraph 0
  const p0 = frag.get(0)
  const t0 = p0.get(0)
  t0.delete(6, 5)

  // edit 4: insert "X" mid-paragraph-1
  const p1 = frag.get(1)
  const t1 = p1.get(0)
  t1.insert(5, 'X')

  // render: paragraphs joined by \n, text only (attributes dropped)
  let out = []
  for (let i = 0; i < frag.length; i++) {
    const el = frag.get(i)
    let s = ''
    for (let j = 0; j < el.length; j++) s += el.get(j).toString()
    out.push(s)
  }
  return out.join('\n')
})

// ---- Fixture 2: agent-path Y.Text 'content' ----------------------------
const textTrace = trace('agent-text', (doc) => {
  const txt = doc.getText('content')
  txt.insert(0, 'agent note')
  txt.insert(6, ' appended')
  txt.delete(0, 6)
  txt.insert(0, '[done] ')
  return txt.toString()
})

const manifest = { generatedBy: 'yjs@13.6.30', fixtures: [fragTrace, textTrace] }
writeFileSync(join(outDir, 'manifest.json'), JSON.stringify(manifest, null, 2))
console.log(`wrote ${manifest.fixtures.length} fixtures (${fragTrace.updateCount} + ${textTrace.updateCount} updates) to ${outDir}`)
console.log('tiptap-frag expected text:', JSON.stringify(fragTrace.expectedText))
console.log('agent-text expected text:', JSON.stringify(textTrace.expectedText))
