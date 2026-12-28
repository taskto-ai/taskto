import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { copyFileSync, mkdirSync, mkdtempSync, realpathSync, rmdirSync, rmSync, writeFileSync } from 'node:fs'
import { homedir, tmpdir, userInfo } from 'node:os'
import { join } from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'
import { fileURLToPath } from 'node:url'

const bin = process.env.TASKTO_WEB_E2E_BIN || fileURLToPath(new URL('../../bin/taskto', import.meta.url))
const sharedHomeTurn = join(tmpdir(), 'tt-computer-shared-home')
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

async function takeSharedHome() {
  for (const end = Date.now() + 90_000; ; await sleep(200)) {
    try {
      mkdirSync(sharedHomeTurn)
      return
    } catch (e) {
      if (e.code !== 'EEXIST') throw e
      assert.ok(Date.now() < end, `another test kept the shared home folder: ${sharedHomeTurn}`)
    }
  }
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
  const agents = []
  const run = (...args) => {
    const [file, ...rest] = command(...args)
    return execFileSync(file, rest, { env, encoding: 'utf8', timeout: 30_000, stdio: ['ignore', 'pipe', 'pipe'] })
  }
  const acceptDockerGroup = () => {
    const { state, list, rules, docker } = JSON.parse(run('sudo-rules', '--json'))
    if (state === 'none') return
    assert.deepEqual({ state, rules, docker }, { state: 'new', rules: [], docker: true })
    const [file, ...rest] = [...prefix, 'sh', '-c', 'umask 077 && cat > "$1"', 'sh']
    execFileSync(file, [...rest, join(home, '.local', 'state', 'taskto', 'node', 'sudo-rules.json')], {
      env,
      input: JSON.stringify({ version: 1, list, accepted: new Date().toISOString() }),
    })
    assert.equal(JSON.parse(run('sudo-rules', '--json')).state, 'accepted')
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
    agent(name, script) {
      const bin = join(prefix === unprivileged ? home : dir, '.local', 'bin')
      const path = join(bin, name)
      mkdirSync(bin, { recursive: true })
      writeFileSync(path, script, { flag: 'wx', mode: 0o755 })
      agents.push(path)
    },
    sharesHome: prefix === unprivileged,
    folder: prefix === unprivileged ? notes : join(home, 'Notes'),
    run,
    acceptDockerGroup,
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
      if (prefix === unprivileged) {
        for (const line of run('folder', 'list').split('\n')) {
          const [id, , , path] = line.split('\t')
          if (path === notes) run('folder', 'remove', id)
        }
        run('unpair')
      }
      for (const path of agents) rmSync(path, { force: true })
      rmSync(dir, { recursive: true, force: true })
    },
  }
}

export const terminalServer = ['-paired-computers', '-computer-terminals']

export async function withComputer(s, flow) {
  const computer = startComputer()
  if (computer.why) {
    assert.notEqual(process.env.GITHUB_ACTIONS, 'true', computer.why)
    s.skip(computer.why)
    return
  }
  if (computer.sharesHome) await takeSharedHome()
  try {
    await flow(s, computer)
  } catch (e) {
    console.error(`the computer's log:\n${computer.logs()}`)
    throw e
  } finally {
    try {
      await computer.remove()
    } finally {
      if (computer.sharesHome) rmdirSync(sharedHomeTurn)
    }
  }
}

export async function pairComputer({ page, base }, computer, { name, password }) {
  await page.goto('/w/1/settings/computers')
  await page.getByRole('button', { name: 'Pair a computer' }).first().click()
  await page.getByLabel('Your password').fill(password)
  await page.getByRole('button', { name: 'Make a code' }).click()
  const code = await page.getByRole('dialog').getByRole('status').locator('code').innerText()
  computer.acceptDockerGroup()
  computer.run('pair', '--server', base, '--code', code, '--name', name)
  computer.run('folder', 'add', computer.folder)
  computer.serve()
  await page.getByRole('button', { name: 'Done' }).click()
  await page.getByRole('button', { name: `Check and accept ${name}` }).click()
  await page.getByRole('checkbox', { name: 'Home' }).check()
  await page.getByRole('dialog').getByLabel('Your password').fill(password)
  await page.getByRole('button', { name: 'Accept this computer' }).click()
  await page.getByText('Online', { exact: true }).waitFor()
}
