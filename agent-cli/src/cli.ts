/**
 * `cgpool` — the published, standalone BYOA agent-daemon CLI.
 *
 * This is the entry point for the public npm package (`npx cgpool …`). It is
 * intentionally tiny: it only knows how to run the BYOA "agent computer"
 * daemon, which talks to a Cgpool server purely over HTTP (no DB/Redis, no
 * repo). The daemon source lives in the main repo
 * (server/src/agents/computer/) and is bundled in by agent-cli/build.mjs, so
 * there's a single source of truth.
 */
import { runComputerDaemon } from '../../server/src/agents/computer/daemon.js'

async function main(): Promise<void> {
  const argv = process.argv.slice(2)
  if (argv[0] === 'agent' && argv[1] === 'computer') {
    await runComputerDaemon(argv.slice(2))
    return
  }
  process.stderr.write(
    'cgpool — run your Cgpool agents on this machine (BYOA)\n\n' +
    'Usage:\n' +
    '  npx cgpool@latest agent computer --pair <code> [--server <url>]   pair this machine\n' +
    '  npx cgpool@latest agent computer [--server <url>]                 start the daemon\n\n' +
    'Needs `claude` (Claude Code) or `codex` on PATH. Get a pairing code from\n' +
    'Cgpool → You → Computers → Add a computer.\n',
  )
  process.exit(argv.length ? 1 : 0)
}

void main().catch((err) => {
  const message = err instanceof Error ? err.message : String(err)
  process.stderr.write(`cgpool: ${message}\n`)
  process.exit(70)
})
