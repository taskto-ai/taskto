import { execFileSync, spawn } from 'node:child_process'
import { existsSync, globSync, mkdirSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { api, inTime } from './support.mjs'

const file = (path) => fileURLToPath(new URL(path, import.meta.url))
const CODE = 'fake-code-0000'

export function fakeWorker({ askTimeout } = {}) {
  let worker
  let root
  const kill = () => worker?.kill('SIGTERM')
  return {
    serverArgs(dir) {
      root = join(dir, 'worker')
      mkdirSync(root, { mode: 0o700 })
      const program = join(dir, 'testworker')
      execFileSync('go', ['build', '-o', program, './testworker'], { cwd: file('.') })
      worker = spawn(program, [root, ...(askTimeout ? [askTimeout] : [])], { stdio: 'inherit' })
      process.once('exit', kill)
      return [
        '-agent',
        '-cli-workers',
        'container',
        '-cli-worker-socket',
        join(root, 'worker.sock'),
        ...(process.env.TASKTO_UNSAFE_PRIVILEGED_AGENTS === 'true' ? ['-unsafe-privileged-agents'] : []),
        '-agent-entry',
        file('../../agent/dist/test-entry.js'),
        '-agent-providers',
        file('testdata/delegation.json'),
      ]
    },
    async signInToClaude(context) {
      await poll('the worker listens', () => existsSync(join(root, 'worker.sock')))
      const login = '/api/me/cli-accounts/claude/login'
      await api(context, 'POST', login)
      await poll('the login asks for its code', async () => (await api(context, 'GET', login)).state === 'waiting')
      await api(context, 'POST', `${login}/code`, { code: CODE })
      await poll('the account is connected', async () => (await api(context, 'GET', login)).state === 'connected')
    },
    script(scenario) {
      const [credentials] = globSync('homes/**/.credentials.json', { cwd: root })
      writeFileSync(join(root, dirname(credentials), 'scenario.json'), JSON.stringify(scenario))
    },
    async stop() {
      process.removeListener('exit', kill)
      if (!worker || worker.exitCode !== null || worker.signalCode !== null) return
      const ended = new Promise((resolve) => worker.once('exit', resolve))
      kill()
      await inTime(ended, 'the fake worker did not stop')
    },
  }
}

export async function poll(what, read, ms = 60_000) {
  const deadline = Date.now() + ms
  while (Date.now() < deadline) {
    const found = await read()
    if (found) return found
    await new Promise((resolve) => setTimeout(resolve, 200))
  }
  throw new Error(`${what}: gave up waiting`)
}
