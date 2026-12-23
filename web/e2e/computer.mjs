import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { copyFileSync, mkdirSync, mkdtempSync, realpathSync, rmSync, writeFileSync } from 'node:fs'
import { homedir, tmpdir, userInfo } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

const bin = process.env.TASKTO_WEB_E2E_BIN || fileURLToPath(new URL('../../bin/taskto', import.meta.url))
const unprivileged = ['setpriv', '--no-new-privs', '--inh-caps=-all', '--ambient-caps=-all']

const privateHome = (dir, home) => [
  'unshare',
  '--user',
  '--map-current-user',
  '--keep-caps',
  '--mount',
  'sh',
  '-c',
  'mount --bind "$1" "$2" && cd / && shift 2 && exec "$@"',
  'sh',
  dir,
  home,
  ...unprivileged,
]

function works([program, ...args]) {
  try {
    execFileSync(program, [...args, 'true'], { stdio: 'ignore' })
    return true
  } catch {
    return false
  }
}

function runner(home) {
  if (process.platform !== 'linux') return { why: 'a computer of its own needs Linux' }
  const dir = mkdtempSync(join(realpathSync(tmpdir()), 'tt-computer-'))
  const prefix = privateHome(dir, home)
  if (works(prefix)) return { dir, prefix }
  if (process.env.RUNNER_ENVIRONMENT === 'github-hosted' && works(unprivileged)) return { dir, prefix: unprivileged }
  rmSync(dir, { recursive: true, force: true })
  return { why: 'this system allows no private home folder, and a test never uses the account’s own' }
}

export function startComputer() {
  const home = userInfo().homedir || homedir()
  const { dir, prefix, why } = runner(home)
  if (why) return { why }
  const program = join(dir, 'taskto')
  copyFileSync(bin, program)
  const own = prefix === unprivileged ? program : join(home, 'taskto')
  const notes = join(dir, 'Notes')
  mkdirSync(notes)
  writeFileSync(join(dir, '.zshrc'), '')
  const env = { PATH: process.env.PATH, HOME: home, USER: userInfo().username, LANG: 'C.UTF-8' }
  const command = (...args) => [...prefix, own, 'node', ...args]
  const run = (...args) => {
    const [file, ...rest] = command(...args)
    return execFileSync(file, rest, { env, encoding: 'utf8', timeout: 30_000, stdio: ['ignore', 'pipe', 'pipe'] })
  }
  let serving
  let logs = ''
  const stop = async () => {
    if (serving && serving.exitCode === null && serving.signalCode === null) {
      await new Promise((resolve) => {
        const kill = setTimeout(() => serving.kill('SIGKILL'), 15_000)
        serving.once('exit', () => {
          clearTimeout(kill)
          resolve()
        })
        serving.kill('SIGTERM')
      })
    }
    serving = undefined
  }
  return {
    folder: prefix === unprivileged ? notes : join(home, 'Notes'),
    run,
    logs: () => logs,
    serve() {
      assert.equal(serving, undefined)
      const [file, ...rest] = command('serve')
      serving = spawn(file, rest, { env, stdio: ['ignore', 'pipe', 'pipe'] })
      for (const stream of [serving.stdout, serving.stderr])
        stream.on('data', (b) => {
          logs += b
        })
    },
    stop,
    async remove() {
      await stop()
      if (prefix === unprivileged) run('unpair')
      rmSync(dir, { recursive: true, force: true })
    },
  }
}
