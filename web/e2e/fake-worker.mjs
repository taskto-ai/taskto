import { execFileSync, spawn } from 'node:child_process'
import { existsSync, mkdirSync, readdirSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { expect } from 'playwright/test'
import { api } from './support.mjs'

const repo = fileURLToPath(new URL('../..', import.meta.url))
const pause = new Int32Array(new SharedArrayBuffer(4))

export function startFakeWorker(parent) {
  const dir = join(parent, 'cli')
  mkdirSync(dir)
  const program = join(dir, 'fakeworker')
  execFileSync('go', ['build', '-o', program, './internal/cliworker/clitest/fakeworker'], { cwd: repo })
  const child = spawn(program, [dir], { stdio: ['pipe', 'ignore', 'inherit'] })
  const socket = join(dir, 'worker.sock')
  for (const end = Date.now() + 10_000; !existsSync(socket); Atomics.wait(pause, 0, 0, 50)) {
    if (Date.now() > end) {
      child.kill('SIGKILL')
      throw new Error('the fake worker did not listen')
    }
  }
  return {
    serverArgs: ['-cli-workers', 'container', '-cli-worker-socket', socket],
    signIn: async (context, scenario) => {
      const loginPath = '/api/me/cli-accounts/claude/login'
      await api(context, 'POST', loginPath, {})
      await api(context, 'POST', `${loginPath}/code`, { code: 'fake-code-0000' })
      // The code is accepted asynchronously. Reading the completed login also saves the account.
      await expect.poll(async () => (await api(context, 'GET', loginPath)).state).toBe('connected')
      const root = join(dir, 'worker')
      const login = readdirSync(root, { recursive: true }).find((path) => path.endsWith('/.credentials.json'))
      writeFileSync(join(root, dirname(login), 'scenario.json'), JSON.stringify(scenario))
    },
    stop: () =>
      new Promise((resolve) => {
        if (child.exitCode !== null || child.signalCode !== null) return resolve()
        const kill = setTimeout(() => child.kill('SIGKILL'), 5_000)
        child.once('exit', () => {
          clearTimeout(kill)
          resolve()
        })
        child.stdin.end()
      }),
  }
}
