/**
 * Attachment excerpt tests: PDF text extraction + same-origin fetch.
 *
 * Covers the two primitives server/src/agents/turn.ts uses to inline an
 * attachment into the agent's wake prompt — no DB, no LLM:
 *   - `pdftotext` on a generated PDF → its text layer
 *   - garbage bytes → empty (pointer-only fallback, never a crash)
 *   - same-origin /uploads fetch → bytes; unknown key → 404
 *
 * The PDF is generated in-test (a minimal single-page PDF) rather than
 * shipping a fixture: the real-world sample used during development is an
 * internal work document, and a hermetic generator keeps the suite free of
 * binary assets. CJK extraction was verified by hand against a real 2.1 MB
 * Chinese requirements PDF (`局部修改：点击后，当前全屏浮层进入局部修改页面`
 * came back intact); ASCII path is covered here.
 *
 * The extraction helper mirrors turn.ts's `extractPdfText` 1:1 (that function
 * is unexported and only reachable through a DB-heavy turn). Keep both in sync.
 *
 * Run: node --import tsx --test server/src/__tests__/agents-attachment-excerpt.test.ts
 */
import { test } from 'node:test'
import assert from 'node:assert/strict'
import http from 'node:http'
import { spawn } from 'node:child_process'

const MAX_PDF_PAGES = 20
const PDF_BODY_TEXT = 'Hello PDF excerpt from the attachment pipeline'

/** Minimal single-page PDF with one text object. pdftotext reconstructs the
 *  xref table when it's absent, so no offsets need to line up. */
function buildPdf(text: string): Buffer {
  const stream = `BT /F1 12 Tf 10 100 Td (${text}) Tj ET`
  const objects = [
    '<< /Type /Catalog /Pages 2 0 R >>',
    '<< /Type /Pages /Kids [3 0 R] /Count 1 >>',
    '<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 200] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>',
    `<< /Length ${stream.length} >>\nstream\n${stream}\nendstream`,
    '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>',
  ]
  const body = objects.map((o, i) => `${i + 1} 0 obj\n${o}\nendobj\n`).join('')
  return Buffer.from(`%PDF-1.4\n${body}trailer\n<< /Root 1 0 R >>\n%%EOF\n`, 'latin1')
}

/** Mirror of turn.ts extractPdfText: pdftotext stdin → stdout, page-capped. */
function extractPdfText(buf: Buffer): Promise<string> {
  return new Promise((resolve) => {
    const child = spawn('pdftotext', ['-q', '-f', '1', '-l', String(MAX_PDF_PAGES), '-', '-'], {
      stdio: ['pipe', 'pipe', 'ignore'],
    })
    const chunks: Buffer[] = []
    let settled = false
    const done = (text: string): void => {
      if (settled) return
      settled = true
      resolve(text.replace(/[ \t]+/g, ' ').trim())
    }
    child.on('error', () => done(''))
    child.on('close', () => done(Buffer.concat(chunks).toString('utf8')))
    child.stdout.on('data', (c: Buffer) => { chunks.push(c) })
    // pdftotext may exit before draining stdin (malformed PDF) → EPIPE.
    child.stdin.on('error', () => { /* surfaced via close/error above */ })
    child.stdin.end(buf)
  })
}

const pdfBytes = buildPdf(PDF_BODY_TEXT)
let baseUrl = ''
let server: http.Server | null = null

test.before(async () => {
  const srv = http.createServer((req, res) => {
    if (req.url === '/uploads/real.pdf') {
      res.writeHead(200, { 'Content-Type': 'application/pdf' })
      res.end(pdfBytes)
    } else {
      res.writeHead(404, { 'Content-Type': 'application/json' })
      res.end('{"error":"not found"}')
    }
  })
  server = srv
  await new Promise<void>((r) => srv.listen(0, r))
  baseUrl = `http://127.0.0.1:${(srv.address() as { port: number }).port}`
})

test.after(() => {
  server?.close()
})

test('PDF text layer is extracted verbatim', async () => {
  const text = await extractPdfText(pdfBytes)
  assert.equal(text, PDF_BODY_TEXT)
})

test('garbage bytes extract to empty (scanned-PDF fallback path)', async () => {
  const text = await extractPdfText(Buffer.from('not a pdf at all {{{%'))
  assert.equal(text, '')
})

test('same-origin fetch returns bytes; unknown key 404s', async () => {
  const ok = await fetch(`${baseUrl}/uploads/real.pdf`)
  assert.equal(ok.status, 200)
  const buf = Buffer.from(await ok.arrayBuffer())
  assert.deepEqual(buf, pdfBytes)

  const miss = await fetch(`${baseUrl}/uploads/nope.pdf`)
  assert.equal(miss.status, 404)
})
