// apply-go-fixture.mjs — reverse direction of the wire-compat check:
// apply Go-generated updates (fixtures/gen-go/) to a real yjs@13.6.30
// doc and assert the rendered text matches what the Go side produced.
import * as Y from 'yjs'
import { readFileSync, readdirSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const here = dirname(fileURLToPath(import.meta.url))
const genDir = join(here, 'gen-go')

function applyTrace(name, topLevel) {
  const files = readdirSync(genDir)
    .filter((f) => f.startsWith(`${name}-`) && f.endsWith('.bin'))
    .sort((a, b) => parseInt(a.split('-').pop()) - parseInt(b.split('-').pop()))
  const doc = new Y.Doc()
  for (const f of files) {
    Y.applyUpdate(doc, new Uint8Array(readFileSync(join(genDir, f))))
  }
  return topLevel(doc)
}

// XmlFragment render: paragraphs joined by \n (text only).
const fragText = applyTrace('go-tiptap-frag', (doc) => {
  const frag = doc.getXmlFragment('default')
  const out = []
  for (let i = 0; i < frag.length; i++) {
    const el = frag.get(i)
    let s = ''
    for (let j = 0; j < el.length; j++) s += el.get(j).toString()
    out.push(s)
  }
  return out.join('\n')
})

const textText = applyTrace('go-agent-text', (doc) => doc.getText('content').toString())

const expectedFrag = 'hello \n<bold>bold</bold> Xtext here'
const expectedText = '[done]  appendednote'

let ok = true
if (fragText !== expectedFrag) {
  console.error(`FAIL go-tiptap-frag:\n  want ${JSON.stringify(expectedFrag)}\n  got  ${JSON.stringify(fragText)}`)
  ok = false
} else {
  console.log('PASS go-tiptap-frag (Node applied Go updates, text identical)')
}
if (textText !== expectedText) {
  console.error(`FAIL go-agent-text:\n  want ${JSON.stringify(expectedText)}\n  got  ${JSON.stringify(textText)}`)
  ok = false
} else {
  console.log('PASS go-agent-text (Node applied Go updates, text identical)')
}
if (!ok) process.exit(1)
console.log('REVERSE WIRE COMPATIBILITY: OK')
