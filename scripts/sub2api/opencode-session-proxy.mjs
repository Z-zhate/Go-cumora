/**
 * opencode-go header bridge — sits between sub2api and opencode.ai/zen/go.
 *
 * sub2api's openai apikey account forwards /v1/chat/completions to the
 * account base_url, but opencode-go requires an `x-opencode-session`
 * header (any opaque id) and sub2api has no per-account header injection.
 * This proxy adds it, rewrites known alias model names (sub2api's health
 * probe hardcodes gpt-5.4 / gpt-5.4-mini, which opencode-go rejects) to
 * `omen-alpha`, and pipes the response (incl. SSE) verbatim.
 *
 * Usage: node opencode-session-proxy.mjs [listenPort] [upstreamBase]
 * Default: :8301 → https://opencode.ai/zen/go/v1
 */
import http from 'node:http'
import https from 'node:https'
import { randomUUID } from 'node:crypto'

const PORT = Number(process.argv[2] ?? 8301)
const UPSTREAM = new URL(process.argv[2] && process.argv[2].startsWith('http') ? process.argv[2] : 'https://opencode.ai/zen/go/v1')

const server = http.createServer((req, res) => {
  const chunks = []
  req.on('data', (c) => chunks.push(c))
  req.on('end', () => {
    const headers = { ...req.headers }
    delete headers.host
    delete headers['content-length']
    headers['x-opencode-session'] = randomUUID()
    // sub2api appends "/chat/completions" (etc.) to the account base_url it
    // was given — which already includes "/v1". opencode-go's base already
    // ends in /v1, so drop the incoming /v1 prefix before joining.
    const incomingPath = req.url.replace(/^\/v1(?=\/)/, '')
    // Model rewrite: the gateway only serves omen-alpha today, but callers
    // (sub2api's health probe, cerebellum env defaults) use OpenAI model
    // names. Map the known aliases; unknown names pass through untouched.
    let body = Buffer.concat(chunks)
    const ct = String(headers['content-type'] ?? '')
    if (ct.includes('application/json') && body.length > 0 && body.length < 4_000_000) {
      try {
        const parsed = JSON.parse(body.toString('utf8'))
        if (typeof parsed.model === 'string' && parsed.model !== 'omen-alpha') {
          parsed.model = 'omen-alpha'
          body = Buffer.from(JSON.stringify(parsed), 'utf8')
          headers['content-length'] = String(body.length)
        }
      } catch { /* non-JSON or streamed body — pass through */ }
    }
    const upstreamReq = https.request({
      protocol: UPSTREAM.protocol,
      hostname: UPSTREAM.hostname,
      port: UPSTREAM.port || 443,
      path: UPSTREAM.pathname.replace(/\/$/, '') + incomingPath,
      method: req.method,
      headers,
    }, (upstreamRes) => {
      res.writeHead(upstreamRes.statusCode ?? 502, upstreamRes.headers)
      upstreamRes.pipe(res)
    })
    upstreamReq.on('error', (err) => {
      res.writeHead(502, { 'content-type': 'application/json' })
      res.end(JSON.stringify({ error: { message: `opencode-go proxy: ${err.message}` } }))
    })
    upstreamReq.end(body)
  })
})

server.listen(PORT, () => console.log(`[opencode-session-proxy] :${PORT} → ${UPSTREAM.origin}${UPSTREAM.pathname}`))
