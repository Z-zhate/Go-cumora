/**
 * Pick which `AgentRuntimeClient` impl this process uses.
 *
 * Default: `inprocClient` — direct DB / Redis access. What the cgpool
 * server has always done, what the in-process scheduler still does.
 *
 * When `CGPOOL_RUNTIME_CLIENT=http` is set, switch to `HttpRuntimeClient`
 * pointed at the cgpool server. This is the mode the per-agent pod
 * runs in: it has no DB credentials, only a JWT and a URL.
 *
 * Required env in http mode:
 *   - CGPOOL_AGENT_RUNTIME_URL    e.g. http://host.docker.internal:5181
 *   - CGPOOL_AGENT_RUNTIME_TOKEN  signed via runtime/jwt.ts
 */
import type { AgentRuntimeClient } from './client.js'
import { HttpRuntimeClient } from './http-client.js'
import { inprocClient } from './inproc-client.js'

function pick(): AgentRuntimeClient {
  if (process.env.CGPOOL_RUNTIME_CLIENT === 'http') {
    const baseUrl = process.env.CGPOOL_AGENT_RUNTIME_URL
    const token = process.env.CGPOOL_AGENT_RUNTIME_TOKEN
    if (!baseUrl || !token) {
      throw new Error('CGPOOL_RUNTIME_CLIENT=http requires CGPOOL_AGENT_RUNTIME_URL + CGPOOL_AGENT_RUNTIME_TOKEN')
    }
    return new HttpRuntimeClient({ baseUrl, token })
  }
  return inprocClient
}

export const runtime: AgentRuntimeClient = pick()
