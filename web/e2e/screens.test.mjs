import { execFileSync, spawn } from 'node:child_process'
import { EventEmitter } from 'node:events'
import {
  existsSync,
  lstatSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'
import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  ApiFailure,
  awaitReady,
  backupReport,
  captureOne,
  captures,
  createCleanup,
  createClient,
  createRecorder,
  hide,
  launch,
  MANIFEST,
  PHASES,
  readManifest,
  recordCaptures,
  redact,
  runSucceeded,
  SCREENS,
  SETTINGS_HEADINGS,
  SETTINGS_TABS,
  SIZES,
  THEMES,
  trapSignals,
  updatesStatus,
  usesConversationFixture,
  withoutPlaywrightDebug,
} from './screens.mjs'

const scriptPath = fileURLToPath(new URL('./screens.mjs', import.meta.url))
const scriptUrl = pathToFileURL(scriptPath).href

const FAKE_TOKEN = 'x'.repeat(43)
const LISTENING = `taskto listening addr=127.0.0.1:1 web_app_built=true setup_token=${FAKE_TOKEN}`

const FAKE_SERVER = `
const [mode, line] = process.argv.slice(1)
if (mode === 'stubborn') process.on('SIGTERM', () => {})
if (mode === 'refuses') {
  console.error('ERROR taskto stopped err="must not be able to act as root"')
  process.exit(3)
}
if (mode === 'wrapper') {
  // A launcher that starts the server without exec: the server ignores SIGTERM, the launcher does not.
  const child = require('node:child_process').spawn(
    process.execPath,
    ['-e', 'process.on("SIGTERM", () => {}); setInterval(() => {}, 1e6)'],
    { stdio: 'ignore' },
  )
  console.error('grandchild ' + child.pid)
  process.on('SIGTERM', () => process.exit(0))
}
if (mode !== 'silent') console.error(line)
setInterval(() => {}, 1e6)
`
const fakes = {
  listening: ['listening', LISTENING],
  notBuilt: ['listening', LISTENING.replace('=true', '=false')],
  silent: ['silent', ''],
  refuses: ['refuses', ''],
  stubborn: ['stubborn', LISTENING],
  wrapper: ['wrapper', LISTENING],
}

const started = []
const start = (fake, options = {}) =>
  launch({
    bin: process.execPath,
    args: ['-e', FAKE_SERVER, ...fake],
    env: process.env,
    ...options,
    track: (server) => {
      started.push(server)
      options.track?.(server)
    },
  })

const alive = (pid) => {
  try {
    process.kill(pid, 0)
    return true
  } catch {
    return false
  }
}

const temps = []
const temp = () => {
  const dir = mkdtempSync(join(tmpdir(), 'tt-screens-test-'))
  temps.push(dir)
  return dir
}
afterEach(async () => {
  await Promise.all(started.splice(0).map((server) => server.stop().catch(() => {})))
  for (const dir of temps.splice(0)) rmSync(dir, { recursive: true, force: true })
})

describe('screens', () => {
  it('names every capture once, as a file that compares between runs', () => {
    const ids = captures({ responsive: true }).map((c) => c.id)
    expect(new Set(ids).size).toBe(ids.length)
    for (const id of ids) expect(id).toMatch(/^[a-z]+-(light|dark)\/[a-z0-9-]+$/)
  })

  it('has no screen name twice and only known phases', () => {
    const names = SCREENS.map((s) => s.name)
    expect(new Set(names).size).toBe(names.length)
    for (const s of SCREENS) expect(PHASES).toContain(s.phase)
  })

  it('captures at the three sizes in both themes', () => {
    expect(SIZES.map((s) => [s.width, s.height])).toEqual([
      [1440, 900],
      [820, 1100],
      [390, 844],
    ])
    expect(THEMES).toEqual(['light', 'dark'])
    const dirs = new Set(captures().map((c) => c.dir))
    expect(dirs.size).toBe(SIZES.length * THEMES.length)
  })

  it('adds touch and desktop sizes in both themes only on request', () => {
    const plan = captures({ responsive: true })
    const extra = [
      ['compact', 320, 568, true],
      ['landscape', 844, 390, true],
      ['laptop', 1280, 720, false],
      ['monitor', 1920, 1080, false],
      ['wide', 2560, 1080, false],
      ['ultrawide', 3440, 1440, false],
    ]
    for (const name of ['home', 'apps', 'server-status-up-to-date']) {
      const ids = plan.filter((c) => c.screen.name === name)
      expect(ids).toHaveLength((SIZES.length + extra.length) * THEMES.length)
      for (const [size, width, height, touch] of extra) {
        for (const theme of THEMES) {
          const capture = ids.find((c) => c.id === `${size}-${theme}/${name}`)
          expect(capture?.size).toMatchObject({ width, height })
          expect(Boolean(capture.size.touch)).toBe(touch)
        }
      }
    }
  })

  it('only exercises drawers and split desks on layouts that offer them', () => {
    const plan = captures({ responsive: true })
    const sizes = (name) => plan.filter((c) => c.screen.name === name && c.theme === 'light').map((c) => c.size.name)
    expect(sizes('drawer')).toEqual(['phone', 'compact'])
    expect(sizes('rail-drawer')).toEqual(['tablet', 'landscape'])
    expect(sizes('desk-narrow-pane')).toEqual(['desktop', 'laptop', 'monitor', 'wide', 'ultrawide'])
    expect(captures().some((c) => c.screen.name === 'desk-narrow-pane')).toBe(false)
  })

  it('lets the CLI select a single responsive comparison without launching the browser', () => {
    const args = [scriptPath, '--list', '--only', 'ultrawide-dark/desk-narrow-pane']
    const list = (...flags) => execFileSync(process.execPath, [...args, ...flags], { encoding: 'utf8' }).trim()
    expect(list()).toBe('')
    expect(list('--responsive')).toBe('ultrawide-dark/desk-narrow-pane')
  })

  it('goes through every tab of the settings page', () => {
    const source = readFileSync(new URL('../src/settings/areas.ts', import.meta.url), 'utf8')
    const tabs = [...source.matchAll(/\{\s*tab: '([a-z-]+)',\s*label: '[^']+',\s*area: '([a-z]+)'/g)].map(
      (m) => `${m[2]}/${m[1]}`,
    )
    expect(tabs.length).toBeGreaterThan(0)
    const notCapturedForEveryMember = ['settings/computers', 'settings/organization-members']
    expect(SETTINGS_TABS).toEqual(tabs.filter((tab) => !notCapturedForEveryMember.includes(tab)))
  })

  it('lists, for each screen, exactly the sizes and themes it is captured at', () => {
    const all = captures()
    for (const screen of SCREENS) {
      const sizes = screen.only ? SIZES.filter((size) => size.name === screen.only) : SIZES
      const expected = sizes.flatMap((size) => THEMES.map((theme) => `${size.name}-${theme}/${screen.name}`))
      expect(all.filter((c) => c.screen === screen).map((c) => c.id)).toEqual(expected)
    }
    expect(SCREENS.filter((s) => s.only).map((s) => [s.name, s.only])).toEqual([
      ['board-drop-cue', 'desktop'],
      ['desk-tip', 'desktop'],
      ['desk-drop-zone', 'desktop'],
      ['drawer', 'phone'],
      ['rail-drawer', 'tablet'],
    ])
    for (const tab of SETTINGS_TABS) {
      const ids = all.filter((c) => c.screen.name === tab.replace('/', '-')).map((c) => c.id)
      expect(ids).toHaveLength(SIZES.length * THEMES.length)
    }
    expect(all).toHaveLength(SCREENS.reduce((n, s) => n + (s.only ? 1 : SIZES.length) * THEMES.length, 0))
  })

  it('has no fixed sleep: a ready check decides when a screen is there', () => {
    expect(readFileSync(scriptPath, 'utf8')).not.toMatch(/waitForTimeout/)
  })
})

describe('ready checks', () => {
  const everything = new Proxy(() => {}, { get: () => () => everything })
  const stand = () => ({
    page: new Proxy({}, { get: () => () => everything }),
    ids: new Proxy({}, { get: () => 'x' }),
    agent: true,
  })

  it('gives every screen a ready check of its own that asks for something', () => {
    for (const screen of new Set(captures({ responsive: true }).map((c) => c.screen))) {
      expect(typeof screen.ready, screen.name).toBe('function')
      expect([screen.ready(stand())].flat().length, screen.name).toBeGreaterThan(0)
    }
    for (const tab of SETTINGS_TABS) expect(SETTINGS_HEADINGS[tab]).toBeTruthy()
  })

  it("opens the account menu by the person's name, through the drawer only where there is one", async () => {
    const run = async (drawer) => {
      const calls = []
      const s = {
        go: async () => {},
        path: () => '/',
        page: {
          getByRole: (role, options) => {
            calls.push(['getByRole', role, options.name])
            const found = {
              isVisible: async () => {
                calls.push(['isVisible', options.name])
                return drawer
              },
              click: async () => calls.push(['click', options.name]),
              name: options.name,
              or: (other) => ({
                first: () => ({ waitFor: async () => calls.push(['waitFor', options.name, other.name]) }),
              }),
            }
            return found
          },
          getByLabel: (label) => {
            calls.push(['getByLabel', label])
            return { click: async () => calls.push(['click', label]) }
          },
          locator: (selector) => {
            calls.push(['locator', selector])
            return { click: async () => calls.push(['click', selector]) }
          },
        },
      }
      await SCREENS.find((x) => x.name === 'account-menu').show(s)
      return calls
    }
    for (const drawer of [false, true]) expect((await run(drawer)).some(([what]) => what === 'locator')).toBe(false)
    for (const drawer of [false, true]) {
      const names = (await run(drawer)).map(([what]) => what)
      expect(names.indexOf('waitFor')).toBeGreaterThanOrEqual(0)
      expect(names.indexOf('waitFor')).toBeLessThan(names.indexOf('isVisible'))
    }
    expect((await run(false)).filter(([what]) => what === 'waitFor')).toEqual([
      ['waitFor', 'Open the menu', 'Account: Ana Ribeiro'],
    ])
    const wide = await run(false)
    expect(wide).toContainEqual(['click', 'Account: Ana Ribeiro'])
    expect(wide).not.toContainEqual(['click', 'Open the menu'])
    const phone = await run(true)
    expect(phone.filter(([what]) => what === 'click').map(([, name]) => name)).toEqual([
      'Open the menu',
      'Account: Ana Ribeiro',
    ])
  })

  const locator = (shows, calls = []) => ({
    first: () => ({
      waitFor: async (options) => {
        calls.push(options)
        if (!shows) throw new Error('locator.waitFor: Timeout 1ms exceeded.\nCall log:\n  - waiting for it')
      },
    }),
  })

  it('waits for every locator of the check, visible', async () => {
    const calls = []
    await awaitReady({ name: 'x', ready: () => [locator(true, calls), locator(true, calls)] }, {}, 123)
    expect(calls).toEqual([
      { state: 'visible', timeout: 123 },
      { state: 'visible', timeout: 123 },
    ])
  })

  it('fails a screen whose check never appears, or that has none', async () => {
    await expect(awaitReady({ name: 'setup', ready: () => [locator(true), locator(false)] }, {})).rejects.toThrow(
      /setup is not what the screen shows/,
    )
    await expect(awaitReady({ name: 'setup' }, {})).rejects.toThrow(/no ready check/)
    await expect(awaitReady({ name: 'setup', ready: () => [] }, {})).rejects.toThrow(/empty ready check/)
  })

  const page = (saved) => ({
    waitForLoadState: async () => {},
    evaluate: async () => {},
    screenshot: async ({ path }) => {
      writeFileSync(path, 'not a real picture')
      saved.push(path)
    },
  })
  const capture = (screen) => ({ id: 'desktop-light/setup', dir: 'desktop-light', screen })

  it.each([
    ['up-to-date', /^No update found at the last check, /, 'Backup succeeded'],
    ['available', 'Update available:', 'Backup succeeded'],
    ['failed', 'The last update run failed', 'Backup succeeded'],
    ['backup-stalled', 'A scheduled backup was missed', 'The backup report is out of date'],
  ])('brings both %s messages into view after the final ready check', async (state, first, second) => {
    const screen = SCREENS.find((entry) => entry.name === `server-status-${state}`)
    const events = []
    const s = {
      go: vi.fn(),
      path: () => '/server/status',
      page: {
        getByRole: () => locator(true),
        getByText: (value) => ({
          first: () => ({ waitFor: async () => events.push(['ready', value]) }),
          evaluate: async (fn) => fn({ closest: () => ({ scrollIntoView: () => events.push(['scroll', value]) }) }),
        }),
        waitForLoadState: async () => {},
        evaluate: async () => events.push('fonts'),
        screenshot: async () => events.push('screenshot'),
      },
    }
    expect(await captureOne(capture(screen), s, { outDir: temp(), written: new Set() })).toEqual({ ok: true })
    const ready = [
      ['ready', first],
      ['ready', second],
    ]
    expect(events).toEqual([...ready, 'fonts', ...ready, ['scroll', first], ['scroll', second], 'screenshot'])
  })

  it('saves a capture once its check shows, and says so', async () => {
    const outDir = temp()
    const saved = []
    const written = new Set()
    const c = capture({ name: 'setup', show: async () => {}, ready: () => locator(true) })
    expect(await captureOne(c, { page: page(saved) }, { outDir, written })).toEqual({ ok: true })
    expect(saved).toEqual([join(outDir, 'desktop-light/setup.png')])
    expect([...written]).toEqual(['desktop-light/setup'])
  })

  it('does not save a screen whose check is missing: a failed capture, no picture', async () => {
    const outDir = temp()
    const saved = []
    const written = new Set()
    const wrong = capture({ name: 'setup', show: async () => {}, ready: () => locator(false) })
    const result = await captureOne(wrong, { page: page(saved) }, { outDir, written })
    expect(result.ok).toBe(false)
    expect(result.error).toMatch(/^setup is not what the screen shows/)
    expect(saved).toEqual([])
    expect(written.size).toBe(0)
    expect(existsSync(join(outDir, 'desktop-light/setup.png'))).toBe(false)

    const none = await captureOne(
      capture({ name: 'setup', show: async () => {} }),
      { page: page(saved) },
      { outDir, written },
    )
    expect(none.ok).toBe(false)
    expect(saved).toEqual([])
  })

  it('replaces a picture an earlier run wrote, never another file at the same path', async () => {
    const outDir = temp()
    mkdirSync(join(outDir, 'desktop-light'), { recursive: true })
    writeFileSync(join(outDir, 'desktop-light/setup.png'), 'someone else’s picture')
    const c = capture({ name: 'setup', show: async () => {}, ready: () => locator(true) })

    const saved = []
    const written = new Set()
    const refused = await captureOne(c, { page: page(saved) }, { outDir, written, owned: new Set() })
    expect(refused.ok).toBe(false)
    expect(refused.error).toMatch(/desktop-light\/setup\.png is there and this script did not write it/)
    expect(saved).toEqual([])
    expect(written.size).toBe(0)
    expect(readFileSync(join(outDir, 'desktop-light/setup.png'), 'utf8')).toBe('someone else’s picture')
    recordCaptures({ outDir, written, failed: ['desktop-light/setup'], prune: false })
    expect(readFileSync(join(outDir, 'desktop-light/setup.png'), 'utf8')).toBe('someone else’s picture')

    const replaced = await captureOne(
      c,
      { page: page(saved) },
      { outDir, written, owned: new Set(['desktop-light/setup']) },
    )
    expect(replaced).toEqual({ ok: true })
    expect(readFileSync(join(outDir, 'desktop-light/setup.png'), 'utf8')).toBe('not a real picture')
  })

  it('fails a capture whose screen could not be brought up', async () => {
    const saved = []
    const c = capture({
      name: 'setup',
      show: async () => {
        throw new Error('no such button')
      },
      ready: () => locator(true),
    })
    const result = await captureOne(c, { page: page(saved) }, { outDir: temp(), written: new Set() })
    expect(result).toEqual({ ok: false, error: 'no such button' })
    expect(saved).toEqual([])
  })
})

describe('synthetic fixtures', () => {
  const now = new Date('2026-12-09T12:00:00Z')
  const versionTag = /^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$/
  const states = ['up-to-date', 'available', 'failed', 'backup-stalled']

  it('gives the conversation list the same transcript fixture as the open conversation', () => {
    expect(usesConversationFixture('conversations')).toBe(true)
    expect(usesConversationFixture('conversation')).toBe(true)
    expect(usesConversationFixture('empty-conversations')).toBe(false)
  })

  it('opens the failed reply details before checking the provider message', async () => {
    const screen = SCREENS.find((screen) => screen.name === 'conversation-failed')
    const click = vi.fn()
    const page = {
      locator: (selector) => {
        expect(selector).toBe('.ui-chat-failed-more > summary')
        return { click }
      },
    }
    await screen.show({ page, path: () => '/', go: vi.fn() })
    expect(click).toHaveBeenCalledOnce()
  })

  it('waits for the composer on first visit, a row in a populated list and a tool in the open conversation', () => {
    const asked = (name) => {
      const wanted = []
      const locator = (what) => ({ what, first: () => locator(what) })
      const page = {
        getByRole: (role, options) => locator({ role, name: String(options?.name) }),
        getByText: (value) => locator({ text: String(value) }),
      }
      const checks = SCREENS.find((screen) => screen.name === name).ready({ page, ids: {}, agent: false })
      for (const check of [checks].flat()) wanted.push(check.what)
      return wanted
    }
    const list = asked('conversations')
    expect(list.some((w) => w.role === 'link' && /Plan the launch week/.test(w.name))).toBe(true)
    const composer = { role: 'heading', name: 'Ask the agent' }
    expect(list).not.toContainEqual(composer)
    for (const name of ['empty-conversations', 'member-empty-conversations']) {
      expect(asked(name)).toContainEqual(composer)
    }
    expect(asked('conversation').some((w) => w.text === 'List files in Files & Docs')).toBe(true)
  })

  it('answers the update status the way the server can: version tags, a fresh check', () => {
    for (const state of states) {
      const status = updatesStatus(state, now)
      expect(status.version).toBe(1)
      expect(status.recorded_version).toMatch(versionTag)
      expect(Date.parse(status.checked)).toBe(now.getTime())
      if (status.available) expect(status.available.version).toMatch(versionTag)
    }
    expect(updatesStatus('available', now).available.version).not.toBe(updatesStatus('available', now).recorded_version)
    expect(updatesStatus('failed', now).last_run).toMatchObject({ result: 'failed', code: 'backup' })
    expect(updatesStatus('up-to-date', now).available).toBeNull()
  })

  it('shows a missed backup and a report that stopped before the next attempt', () => {
    const late = backupReport('backup-stalled', now)
    expect(late.health).toBe('late')
    expect(Date.parse(late.last_success)).toBeLessThan(Date.parse(late.last_attempt))
    expect(Date.parse(late.last_attempt)).toBeLessThanOrEqual(Date.parse(late.last_error_at))
    expect(Date.parse(late.last_error_at)).toBeLessThanOrEqual(Date.parse(late.reported_at))
    expect(Date.parse(late.reported_at)).toBeLessThan(Date.parse(late.next_attempt))
    expect(Date.parse(late.next_attempt)).toBeLessThan(Date.parse(late.due_by))
    expect(Date.parse(late.due_by)).toBeLessThan(now.getTime())
  })

  it.each(['up-to-date', 'available', 'failed'])('keeps a current backup report when the update is %s', (state) => {
    const report = backupReport(state, now)
    expect(report).toMatchObject({ health: 'ok', reported_at: now.toISOString(), last_success: now.toISOString() })
    expect(Date.parse(report.next_attempt)).toBeGreaterThan(now.getTime())
    expect(Date.parse(report.due_by)).toBeGreaterThan(Date.parse(report.next_attempt))
  })
})

describe('launch', () => {
  it('resolves when the server says it listens, hides its setup token, and stops it', async () => {
    const server = await start(fakes.listening)
    expect(server.base).toBe('http://127.0.0.1:1')
    expect(server.token).toBe(FAKE_TOKEN)
    expect(server.logs()).not.toContain(FAKE_TOKEN)
    expect(server.logs()).toContain('setup_token=[hidden]')
    const pid = server.proc.pid
    expect(alive(pid)).toBe(true)
    await server.stop()
    expect(alive(pid)).toBe(false)
  })

  it('stops and reaps its child when the web app is not built', async () => {
    const err = await start(fakes.notBuilt).catch((e) => e)
    expect(err.message).toMatch(/web app is not built/)
    expect(alive(err.server.proc.pid)).toBe(false)
  })

  it('stops and reaps its child when the server never says it listens', async () => {
    const err = await start(fakes.silent, { timeoutMs: 100 }).catch((e) => e)
    expect(err.message).toMatch(/did not start in time/)
    expect(alive(err.server.proc.pid)).toBe(false)
  })

  it('keeps what a server that exits says, for the reason it gives', async () => {
    const err = await start(fakes.refuses).catch((e) => e)
    expect(err.message).toMatch(/the server exited \(3\)/)
    expect(err.server.logs()).toMatch(/must not be able to act as root/)
  })

  it('rejects, with nothing left, when the program does not exist', async () => {
    const err = await launch({ bin: join(temp(), 'missing'), args: [], env: {} }).catch((e) => e)
    expect(err.message).toMatch(/did not start/)
    expect(err.message).not.toContain(tmpdir())
  })

  it('kills a server that ignores SIGTERM', async () => {
    const server = await start(fakes.stubborn, { killAfterMs: 50 })
    const pid = server.proc.pid
    await server.stop()
    expect(alive(pid)).toBe(false)
  })

  it('stops what a launcher started too, not only the launcher', async () => {
    const server = await start(fakes.wrapper, { killAfterMs: 50 })
    const grandchild = Number(server.logs().match(/grandchild (\d+)/)[1])
    try {
      expect(alive(grandchild)).toBe(true)
      await server.stop()
      expect(alive(server.proc.pid)).toBe(false)
      expect(alive(grandchild)).toBe(false)
    } finally {
      if (alive(grandchild)) process.kill(grandchild, 'SIGKILL')
    }
  })

  it('hands the child to `track` as soon as it exists, before it is ready', async () => {
    let tracked
    const pending = start(fakes.silent, { timeoutMs: 100, track: (server) => (tracked = server) })
    expect(tracked.proc.pid).toBeGreaterThan(0)
    await pending.catch(() => {})
    expect(alive(tracked.proc.pid)).toBe(false)
  })
})

describe('the cleanup', () => {
  it('runs what was added once, last first, awaited, and goes on past a failure', async () => {
    const cleanup = createCleanup()
    const order = []
    cleanup.add(async () => {
      await Promise.resolve()
      order.push('directory')
    })
    cleanup.add(() => {
      throw new Error('the server would not stop')
    })
    cleanup.add(() => order.push('browser'))
    await Promise.all([cleanup.run(), cleanup.run()])
    await cleanup.run()
    expect(order).toEqual(['browser', 'directory'])
    expect(cleanup.closing).toBe(true)
  })

  it('undoes at once what is added after it began, such as a server spawned as it was interrupted', async () => {
    const cleanup = createCleanup()
    await cleanup.run()
    let undone = false
    cleanup.add(() => {
      undone = true
    })
    await Promise.resolve()
    await Promise.resolve()
    expect(undone).toBe(true)
  })

  it('has a synchronous last resort for a process that is leaving', () => {
    const cleanup = createCleanup()
    const seen = []
    cleanup.add(
      async () => {},
      () => seen.push('first'),
    )
    cleanup.add(
      async () => {},
      () => {
        throw new Error('already gone')
      },
    )
    cleanup.add(
      async () => {},
      () => seen.push('last'),
    )
    cleanup.last()
    expect(seen).toEqual(['last', 'first'])
  })

  it('answers each signal with the cleanup, then the conventional exit code', async () => {
    const codes = { SIGINT: 130, SIGTERM: 143, SIGHUP: 129 }
    for (const [signal, code] of Object.entries(codes)) {
      const target = new EventEmitter()
      const cleanup = createCleanup()
      let cleaned = false
      cleanup.add(async () => {
        await Promise.resolve()
        cleaned = true
      })
      let leave
      const left = new Promise((resolve) => {
        leave = resolve
      })
      const untrap = trapSignals(cleanup, { target, exit: (n) => leave({ n, cleaned }), say: () => {} })
      expect(target.listenerCount(signal)).toBe(1)
      target.emit(signal)
      expect(await left).toEqual({ n: code, cleaned: true })
      untrap()
      expect(target.listenerCount(signal)).toBe(0)
    }
  })

  const INTERRUPTED = `
    import { rmSync } from 'node:fs'
    const [url, dir, ...fake] = process.argv.slice(1)
    const { createCleanup, trapSignals, launch } = await import(url)
    const cleanup = createCleanup()
    trapSignals(cleanup, { say: () => {} })
    cleanup.add(() => rmSync(dir, { recursive: true, force: true }))
    launch({
      bin: process.execPath,
      args: ['-e', ...fake],
      env: process.env,
      track: (server) => {
        cleanup.add(() => server.stop(), () => server.kill())
        console.log('spawned ' + server.proc.pid)
      },
    }).then(
      () => { console.log('ready'); setInterval(() => {}, 1e6) },
      (err) => console.log('failed ' + err.message),
    )
  `

  const interrupted = async (mode, signal, code) => {
    const dir = temp()
    const child = spawn(
      process.execPath,
      [
        '--input-type=module',
        '-e',
        INTERRUPTED,
        scriptUrl,
        dir,
        FAKE_SERVER,
        ...(mode === 'startup' ? fakes.silent : fakes.listening),
      ],
      { stdio: ['ignore', 'pipe', 'inherit'] },
    )
    let out = ''
    let serverPid
    let finished = false
    const waits = []
    child.stdout.on('data', (chunk) => {
      out += chunk
      const spawned = out.match(/spawned (\d+)/)
      if (spawned) serverPid = Number(spawned[1])
      for (const wait of waits.splice(0)) wait()
    })
    const exited = new Promise((resolve) => child.once('close', (c, s) => resolve({ code: c, signal: s })))
    const failedToSpawn = new Promise((_, reject) => child.once('error', reject))
    const until = (marker) =>
      Promise.race([
        (async () => {
          while (!out.includes(marker)) await new Promise((resolve) => waits.push(resolve))
        })(),
        failedToSpawn,
        exited.then((result) => {
          throw new Error(
            `the child ended before it printed "${marker}": ${JSON.stringify(result)}, said: ${out.trim()}`,
          )
        }),
      ])
    try {
      await until(mode === 'startup' ? 'spawned' : 'ready')
      expect(alive(serverPid)).toBe(true)
      child.kill(signal)
      expect(await exited).toEqual({ code, signal: null })
      expect(alive(serverPid)).toBe(false)
      expect(existsSync(dir)).toBe(false)
      finished = true
    } finally {
      if (!finished) {
        if (serverPid !== undefined && alive(serverPid)) process.kill(serverPid, 'SIGKILL')
        child.kill('SIGKILL')
      }
    }
  }

  it('on SIGINT while the server is starting: the server is reaped, the directory removed, exit 130', () =>
    interrupted('startup', 'SIGINT', 130))
  it('on SIGINT with the server up and the run waiting: the same', () => interrupted('running', 'SIGINT', 130))
  it('on SIGTERM: exit 143, nothing left', () => interrupted('startup', 'SIGTERM', 143))
  it('on SIGHUP: exit 129, nothing left', () => interrupted('running', 'SIGHUP', 129))
})

describe('the script’s own HTTP client', () => {
  const COOKIE = 'fake-session-value-for-test'
  const TOKEN = 'fake-setup-token-for-test'
  const PASSWORD = 'fake-password-for-test'

  const serve = async () => {
    const seen = []
    const server = createServer((req, res) => {
      let body = ''
      req.on('data', (chunk) => {
        body += chunk
      })
      req.on('end', () => {
        seen.push({ method: req.method, url: req.url, cookie: req.headers.cookie, type: req.headers['content-type'] })
        res.setHeader('Content-Type', 'application/json')
        if (req.url === '/api/setup') {
          res.setHeader('Set-Cookie', [`tt_session=${COOKIE}; Path=/; HttpOnly`, 'other=1; Path=/'])
          return res.end(JSON.stringify({ ok: true }))
        }
        if (req.url === '/api/logout') {
          res.setHeader('Set-Cookie', 'other=; Path=/; Max-Age=0')
          res.statusCode = 204
          return res.end()
        }
        res.statusCode = req.url === '/api/denied' ? 401 : 500
        res.end(JSON.stringify({ code: 'sample_code', error: `${req.headers.cookie} ${body}` }))
      })
    })
    await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve))
    return { server, seen, base: `http://127.0.0.1:${server.address().port}` }
  }

  it('keeps the session cookie in memory, sends it back, and hands it to a browser context', async () => {
    const { server, seen, base } = await serve()
    try {
      const client = createClient(base)
      expect(await client.call('POST', '/api/setup', { password: PASSWORD, setup_token: TOKEN })).toEqual({ ok: true })
      expect(client.cookies()).toEqual([
        { name: 'tt_session', value: COOKIE, url: base },
        { name: 'other', value: '1', url: base },
      ])
      await expect(client.call('GET', '/api/other')).rejects.toBeInstanceOf(ApiFailure)
      expect(seen[1].cookie).toBe(`tt_session=${COOKIE}; other=1`)
      expect(seen[0].type).toBe('application/json')
      expect(await client.call('POST', '/api/logout', {})).toBeNull()
      expect(client.cookies().map((c) => c.name)).toEqual(['tt_session'])
    } finally {
      server.close()
    }
  })

  it('reports a failed call as its method, path and status or code, never what was sent or got', async () => {
    const { server, base } = await serve()
    try {
      const client = createClient(base)
      await client.call('POST', '/api/setup', { password: PASSWORD, setup_token: TOKEN })
      const failed = await client
        .call('POST', '/api/seed', { password: PASSWORD, setup_token: TOKEN })
        .catch((err) => err)
      expect(failed).toBeInstanceOf(ApiFailure)
      expect(failed.message).toBe('POST /api/seed: 500 (sample_code)')
      const denied = await client.call('GET', '/api/denied').catch((err) => err)
      expect(denied.message).toBe('GET /api/denied: 401 (sample_code)')
      for (const err of [failed, denied]) {
        for (const secret of [COOKIE, TOKEN, PASSWORD]) {
          expect(err.message).not.toContain(secret)
          expect(String(err.stack)).not.toContain(secret)
          expect(JSON.stringify({ ...err })).not.toContain(secret)
        }
      }
    } finally {
      server.close()
    }
  })

  it('reports a call that got no answer by its error code, with no address and no raw error', async () => {
    const { server, base } = await serve()
    await new Promise((resolve) => server.close(resolve))
    const err = await createClient(base)
      .call('POST', '/api/setup', { password: PASSWORD })
      .catch((e) => e)
    expect(err.message).toBe('POST /api/setup: no answer (ECONNREFUSED)')
    expect(err.message).not.toContain('127.0.0.1')
    expect(err.message).not.toContain(PASSWORD)
  })

  it('redacts the setup token and every value it was told to hide', () => {
    hide('a-value-to-hide')
    expect(redact(`setup_token=${FAKE_TOKEN} and a-value-to-hide`)).toBe('setup_token=[hidden] and [hidden]')
  })

  it('turns off Playwright’s debug traces, which print every call’s arguments, and keeps the rest', () => {
    expect(withoutPlaywrightDebug('pw:channel')).toBeUndefined()
    expect(withoutPlaywrightDebug('pw:api, other:thing pw:browser*')).toBe('other:thing,-pw:*')
    expect(withoutPlaywrightDebug('*')).toBe('*,-pw:*')
    expect(withoutPlaywrightDebug(undefined)).toBeUndefined()
  })
})

describe('the output folder', () => {
  const put = (outDir, id, content = 'picture') => {
    mkdirSync(join(outDir, id.split('/')[0]), { recursive: true })
    writeFileSync(join(outDir, `${id}.png`), content)
  }
  const has = (outDir, id) => existsSync(join(outDir, `${id}.png`))

  it('never deletes a file it did not write, in a full run or after a failed one', () => {
    const outDir = temp()
    mkdirSync(join(outDir, 'desktop-light'), { recursive: true })
    writeFileSync(join(outDir, 'desktop-light/foreign.png'), 'someone else’s picture')
    writeFileSync(join(outDir, 'notes.txt'), 'notes')
    writeFileSync(join(outDir, 'desktop-light/readme.md'), 'readme')

    put(outDir, 'desktop-light/boards')
    recordCaptures({ outDir, written: new Set(['desktop-light/boards']), prune: true })
    recordCaptures({ outDir, written: new Set(), failed: ['desktop-light/boards'], prune: false })
    recordCaptures({ outDir, written: new Set(), prune: true })

    expect(readFileSync(join(outDir, 'desktop-light/foreign.png'), 'utf8')).toBe('someone else’s picture')
    expect(readFileSync(join(outDir, 'notes.txt'), 'utf8')).toBe('notes')
    expect(existsSync(join(outDir, 'desktop-light/readme.md'))).toBe(true)
  })

  it('prunes what an earlier run wrote and this one did not, only after a run that failed nowhere', () => {
    const outDir = temp()
    for (const id of ['desktop-light/boards', 'desktop-light/old-screen', 'phone-dark/drawer']) put(outDir, id)
    recordCaptures({
      outDir,
      written: new Set(['desktop-light/boards', 'desktop-light/old-screen', 'phone-dark/drawer']),
    })
    expect([...readManifest(outDir)].sort()).toEqual([
      'desktop-light/boards',
      'desktop-light/old-screen',
      'phone-dark/drawer',
    ])

    recordCaptures({ outDir, written: new Set(['desktop-light/boards']), prune: false })
    expect(has(outDir, 'desktop-light/old-screen')).toBe(true)

    const { removed } = recordCaptures({ outDir, written: new Set(['desktop-light/boards']), prune: true })
    expect(removed).toEqual(['desktop-light/old-screen', 'phone-dark/drawer'])
    expect(has(outDir, 'desktop-light/old-screen')).toBe(false)
    expect(has(outDir, 'phone-dark/drawer')).toBe(false)
    expect(has(outDir, 'desktop-light/boards')).toBe(true)
    expect([...readManifest(outDir)]).toEqual(['desktop-light/boards'])
  })

  it('in a filtered run, drops the old picture of a selected capture that failed or was skipped, and keeps the rest', () => {
    const outDir = temp()
    const ids = ['desktop-light/boards', 'desktop-light/conversation', 'desktop-light/home']
    for (const id of ids) put(outDir, id, 'old')
    recordCaptures({ outDir, written: new Set(ids) })
    recordCaptures({
      outDir,
      written: new Set(),
      failed: ['desktop-light/boards', 'desktop-light/conversation'],
      prune: false,
    })
    expect(has(outDir, 'desktop-light/boards')).toBe(false)
    expect(has(outDir, 'desktop-light/conversation')).toBe(false)
    expect(has(outDir, 'desktop-light/home')).toBe(true)
    expect([...readManifest(outDir)]).toEqual(['desktop-light/home'])
  })

  it('removes the old picture of a capture that failed, since it would pass for the screen', () => {
    const outDir = temp()
    put(outDir, 'desktop-light/boards', 'old')
    recordCaptures({ outDir, written: new Set(['desktop-light/boards']) })
    recordCaptures({ outDir, written: new Set(), failed: ['desktop-light/boards'] })
    expect(has(outDir, 'desktop-light/boards')).toBe(false)
  })

  it('does not trust a manifest that names anything but its own kind of file', () => {
    const outDir = temp()
    const victim = join(temp(), 'victim.png')
    writeFileSync(victim, 'not yours')
    writeFileSync(
      join(outDir, MANIFEST),
      JSON.stringify({ captures: [`../${victim}`, victim, '../../etc/passwd', 'desktop-light/ok', 7] }),
    )
    expect([...readManifest(outDir)]).toEqual(['desktop-light/ok'])
    recordCaptures({ outDir, written: new Set(), prune: true })
    expect(existsSync(victim)).toBe(true)
  })

  it('makes the run fail when the manifest cannot be written, and still lets the cleanup go on', () => {
    const outDir = temp()
    mkdirSync(join(outDir, MANIFEST), { recursive: true })
    put(outDir, 'desktop-light/boards')
    const failures = []
    const record = createRecorder({
      outDir,
      written: new Set(['desktop-light/boards']),
      failedIds: [],
      skipped: [],
      failures,
    })
    const errors = vi.spyOn(console, 'error').mockImplementation(() => {})
    try {
      expect(() => record(true)).not.toThrow()
      expect(failures).toHaveLength(1)
      expect(failures[0]).toMatch(new RegExp(`^could not update ${MANIFEST.replace('.', '\\.')}: `))
      expect(errors).toHaveBeenCalledTimes(1)
      record(false)
      expect(failures).toHaveLength(1)
    } finally {
      errors.mockRestore()
    }
  })

  it('removes the pictures of a run whose manifest failed, so the next run can write them, and keeps the owned ones', () => {
    const outDir = temp()
    mkdirSync(join(outDir, MANIFEST), { recursive: true })
    put(outDir, 'desktop-light/boards', 'new, not in any manifest')
    put(outDir, 'desktop-light/home', 'replaced, but an earlier run wrote it')
    const record = createRecorder({
      outDir,
      written: new Set(['desktop-light/boards', 'desktop-light/home']),
      owned: new Set(['desktop-light/home']),
      failedIds: [],
      skipped: [],
      failures: [],
    })
    const errors = vi.spyOn(console, 'error').mockImplementation(() => {})
    try {
      record(false)
    } finally {
      errors.mockRestore()
    }
    expect(has(outDir, 'desktop-light/boards')).toBe(false)
    expect(has(outDir, 'desktop-light/home')).toBe(true)
  })

  it('never writes through a symbolic link at the manifest’s path, and writes the manifest whole', () => {
    const outDir = temp()
    const target = join(temp(), 'precious.txt')
    writeFileSync(target, 'not a manifest')
    symlinkSync(target, join(outDir, MANIFEST))
    put(outDir, 'desktop-light/boards')
    expect(readManifest(outDir).size).toBe(0)
    expect(() => recordCaptures({ outDir, written: new Set(['desktop-light/boards']) })).toThrow(/symbolic link/)
    expect(readFileSync(target, 'utf8')).toBe('not a manifest')
    expect(lstatSync(join(outDir, MANIFEST)).isSymbolicLink()).toBe(true)

    const plain = temp()
    recordCaptures({ outDir: plain, written: new Set(['desktop-light/boards']) })
    expect(readdirSync(plain)).toEqual([MANIFEST])
  })

  it('counts a --strict run that the browser complained about as failed, for the exit status and the pruning', () => {
    const issues = new Set(['desktop-light/home: console: boom'])
    expect(runSucceeded({ failures: [], issues: new Set(), strict: true })).toBe(true)
    expect(runSucceeded({ failures: [], issues, strict: false })).toBe(true)
    expect(runSucceeded({ failures: [], issues, strict: true })).toBe(false)
    expect(runSucceeded({ failures: ['x'], issues: new Set(), strict: false })).toBe(false)
  })

  it('records without a failure when the manifest can be written', () => {
    const outDir = temp()
    put(outDir, 'desktop-light/boards')
    const failures = []
    createRecorder({
      outDir,
      written: new Set(['desktop-light/boards']),
      failedIds: [],
      skipped: [],
      failures,
    })(true)
    expect(failures).toEqual([])
    expect([...readManifest(outDir)]).toEqual(['desktop-light/boards'])
  })

  it('starts from nothing when there is no manifest, or a broken one', () => {
    const outDir = temp()
    expect(readManifest(outDir).size).toBe(0)
    writeFileSync(join(outDir, MANIFEST), '{ not json')
    expect(readManifest(outDir).size).toBe(0)
  })
})
