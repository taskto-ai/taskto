import assert from 'node:assert/strict'
import { scenario, setUp, TOUCH_TARGET } from '../support.mjs'

const BASE = '/api/workspaces/1/conversations/1'
const COMMAND = 'go test ./internal/importer/... -run TestDates -count=1 -v -race -timeout 5m -tags integration,slow'

const meta = {
  id: 1,
  workspace_id: 1,
  title: 'Fix the failing tests',
  archived_at: null,
  created_at: '2026-11-18T10:00:00.000Z',
  updated_at: '2026-11-18T10:00:00.000Z',
  cli_permissions: 'ask',
  origin: { kind: 'user' },
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
}

const call = (id, name, args) => ({
  id: 2,
  kind: 'pi.assistant',
  model: [
    {
      role: 'assistant',
      content: [{ type: 'toolCall', id, name, arguments: args }],
      stopReason: 'toolUse',
    },
  ],
})

const user = { id: 1, kind: 'pi.user', model: [{ role: 'user', content: 'Fix the failing tests.' }] }

const cliView = {
  entries: [user, call('c1', 'cli_turn', { cli: 'claude', model: 'default' })],
  docs: {
    'pi.live': {
      run: { taskId: 4 },
      tools: [
        {
          callId: 'c1',
          name: 'cli_turn',
          status: 'running',
          output: '$ go test ./internal/importer/...\n? Claude Code asks to use Bash',
        },
      ],
    },
  },
}

const browserView = {
  entries: [
    { id: 1, kind: 'pi.user', model: [{ role: 'user', content: 'Download my statements.' }] },
    call('c1', 'browser_help', { tab: 'T1', reason: 'login', message: 'Sign in to the bank, then press Done.' }),
  ],
  docs: { 'pi.live': {} },
}

async function mock(page, { view, cli = false, browser = false }) {
  await page.route(new RegExp(`${BASE}$`), (route) => route.fulfill({ json: meta }))
  await page.route(new RegExp(`${BASE}/model$`), (route) =>
    route.fulfill({
      json: cli ? { provider: 'cli-claude', model_id: 'default' } : { provider: 'script', model_id: 'a' },
    }),
  )
  await page.route(/\/api\/workspaces\/1\/models$/, (route) =>
    route.fulfill({
      json: {
        providers: [
          { provider: 'script', name: 'Scripted', scope: 'instance', models: [{ id: 'a', name: 'Scripted' }] },
          { provider: 'cli-claude', name: 'Claude Code', scope: 'cli', models: [{ id: 'default', name: 'default' }] },
        ],
      },
    }),
  )
  await page.route(/\/api\/me\/cli-accounts$/, (route) =>
    route.fulfill({
      json: {
        enabled: true,
        mode: 'local',
        accounts: [
          {
            id: 'claude',
            cli: 'claude',
            slot: 1,
            label: '',
            name: 'Claude Code',
            available: true,
            state: 'reconnect',
            auth_method: '',
            limits: [],
            limits_at: null,
            login: null,
          },
        ],
      },
    }),
  )
  await page.route(new RegExp(`${BASE}/cli-permissions$`), (route) =>
    route.fulfill({
      json: {
        requests: cli
          ? [
              {
                id: 'q1',
                turn: 't1',
                cli: 'claude',
                tool: 'Bash',
                input: COMMAND,
                asked_at: '2026-11-18T10:00:00.000Z',
              },
            ]
          : [],
      },
    }),
  )
  await page.route(/\/api\/me\/browser$/, (route) =>
    route.fulfill({
      json: {
        enabled: browser,
        browsers: { personal: { available: browser, running: browser, live: browser } },
      },
    }),
  )
  await page.route(new RegExp(`${BASE}/events$`), (route) =>
    route.fulfill({
      status: 200,
      headers: { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-store' },
      body: `data: ${JSON.stringify({ type: 'value', value: view })}\n\n`,
    }),
  )
}

async function open(s, size, mocks) {
  const { page } = s
  await setUp(s)
  await page.setViewportSize(size)
  await mock(page, mocks)
  await page.goto('/w/1/conversations/1')
  await page.locator('.ui-chat-head').waitFor()
}

const inView = (page, locator) =>
  locator.evaluate((el) => {
    const r = el.getBoundingClientRect()
    return {
      top: r.top,
      bottom: r.bottom,
      height: r.height,
      start: r.left,
      end: r.right,
      window: innerHeight,
      width: innerWidth,
    }
  })

for (const [width, height] of [
  [390, 844],
  [360, 640],
  [320, 568],
  [844, 390],
]) {
  scenario(
    `at ${width}x${height} a permission question and the sign-in notice leave Allow and Deny in view, 44px high`,
    async (s) => {
      const { page } = s
      await open(s, { width, height }, { view: cliView, cli: true })
      const question = page.getByRole('region', { name: 'Claude Code asks to use Bash' })
      await question.waitFor()
      assert.equal(await question.evaluate((el) => Boolean(el.closest('.ui-chat-notices'))), false)
      assert.equal(await question.evaluate((el) => el.closest('.ui-chat-ask') !== null), true)
      for (const name of ['Allow this request', 'Deny']) {
        const box = await inView(page, question.getByRole('button', { name }))
        assert.ok(box.top >= 0 && box.bottom <= box.window, `${name} is at ${box.top}-${box.bottom} in ${box.window}px`)
        assert.ok(box.start >= 0 && box.end <= box.width, `${name} is at ${box.start}-${box.end} in ${box.width}px`)
        assert.ok(box.height >= TOUCH_TARGET - 0.5, `${name} is ${box.height}px high`)
      }
      const doc = await page.evaluate(() => ({ y: scrollY, height: document.documentElement.scrollHeight }))
      assert.equal(doc.y, 0)
      assert.ok(doc.height <= height, `the page is ${doc.height}px tall in ${height}px`)
      if (height >= 500) {
        const field = await inView(page, page.locator('.ui-chat-composer textarea'))
        assert.ok(field.top < field.window, `the message box starts at ${field.top}px in ${field.window}px`)
      }
      if (height >= 700) {
        const send = await inView(page, page.getByRole('button', { name: /^(Send|Send now|Send when done)$/ }).first())
        assert.ok(send.bottom <= send.window, `the message box ends at ${send.bottom}px in ${send.window}px`)
      }
      assert.equal(await page.getByText('Answer the request above to go on').count(), 1)
      assert.equal(await page.getByRole('region', { name: 'Reconnect Claude Code' }).count(), 0)
    },
    { touch: true, contextOptions: { isMobile: true } },
  )
}

scenario('the permission question keeps Allow primary and Deny quiet on a desktop', async (s) => {
  const { page } = s
  await open(s, { width: 1280, height: 800 }, { view: cliView, cli: true })
  const question = page.getByRole('region', { name: 'Claude Code asks to use Bash' })
  await question.waitFor()
  const classes = async (name) => (await question.getByRole('button', { name }).getAttribute('class')) ?? ''
  assert.match(await classes('Allow this request'), /ui-button-primary/)
  assert.doesNotMatch(await classes('Deny'), /ui-button-primary/)
  assert.equal(await question.getByText('Allow permits it once; Deny refuses it.').count(), 1)
})

for (const [label, width, height, options] of [
  ['a phone', 390, 844, { touch: true, contextOptions: { isMobile: true } }],
  ['a desktop', 1280, 800, {}],
]) {
  scenario(
    `on ${label} the hand-over card has one primary action: Take over, then Done`,
    async (s) => {
      const { page } = s
      await open(s, { width, height }, { view: browserView, browser: true })
      const card = page.getByRole('region', { name: 'The agent needs you in the browser' })
      await card.waitFor()
      const primaries = () =>
        card
          .getByRole('button')
          .evaluateAll((els) =>
            els.filter((el) => el.classList.contains('ui-button-primary')).map((el) => el.textContent.trim()),
          )
      assert.deepEqual(await primaries(), ['Take over'])
      assert.equal(await card.getByText('The agent is waiting for you.').count(), 1)
      assert.equal(await card.locator('.ui-browser-note').count(), 1)
      await card.getByRole('button', { name: 'Take over' }).click()
      await page.waitForFunction(
        () =>
          [...document.querySelectorAll('.ui-browser-help button.ui-button-primary')]
            .map((b) => b.textContent.trim())
            .join() === 'Done',
      )
      assert.deepEqual(await primaries(), ['Done'])
    },
    options,
  )
}

scenario(
  'on a phone without a live view Done is the one primary action and every button is 44px high',
  async (s) => {
    const { page } = s
    await open(s, { width: 390, height: 844 }, { view: browserView, browser: false })
    const card = page.getByRole('region', { name: 'The agent needs you in the browser' })
    await card.waitFor()
    const primaries = await card
      .getByRole('button')
      .evaluateAll((els) =>
        els.filter((el) => el.classList.contains('ui-button-primary')).map((el) => el.textContent.trim()),
      )
    assert.deepEqual(primaries, ['Done'])
    for (const name of ['Take over', 'Done', 'Not now']) {
      const box = await inView(page, card.getByRole('button', { name }))
      assert.ok(box.height >= TOUCH_TARGET - 0.5, `${name} is ${box.height}px high`)
      assert.ok(box.bottom <= box.window, `${name} is below the screen`)
    }
  },
  { touch: true, contextOptions: { isMobile: true } },
)

for (const [width, height] of [
  [320, 568],
  [844, 390],
]) {
  scenario(
    `at ${width}x${height} the members' notice scrolls with the thread, with Got it in view and gone once chosen`,
    async (s) => {
      const { page } = s
      await open(s, { width, height }, { view: { entries: [user], docs: {} } })
      const confirm = page.getByRole('button', { name: 'Got it' })
      await page.waitForFunction(() => {
        const button = [...document.querySelectorAll('.ui-chat-told button')].find((el) => !el.disabled)
        const thread = button?.closest('.ui-chat-transcript').getBoundingClientRect()
        const box = button?.getBoundingClientRect()
        return box && box.top >= thread.top && box.bottom <= thread.bottom
      })
      const box = await inView(page, confirm)
      assert.ok(box.height >= TOUCH_TARGET - 0.5, `Got it is ${box.height}px high`)
      await confirm.tap()
      await confirm.waitFor({ state: 'detached' })
      await page.reload()
      await page.locator('.ui-chat-msg').first().waitFor()
      await page.waitForLoadState('networkidle')
      assert.equal(await confirm.count(), 0)
    },
    { viewport: { width, height }, touch: true },
  )
}
