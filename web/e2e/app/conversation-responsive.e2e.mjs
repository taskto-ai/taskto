import assert from 'node:assert/strict'
import { join } from 'node:path'
import { api, scenario, setUp } from '../support.mjs'

const model = { provider: 'cli-claude', model_id: 'default' }
const meta = {
  id: 1,
  workspace_id: 1,
  title: 'Review the release notes and the remaining changes',
  archived_at: null,
  created_at: '2026-12-14T10:00:00Z',
  updated_at: '2026-12-14T10:00:00Z',
  cli_permissions: 'ask',
  origin: null,
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
  pending_questions: 1,
  model,
}
const base = '/api/workspaces/1/conversations'
const path = '/w/1/conversations/1'
const prose = 'The release notes list the changes to the import flow and the updated help pages. '
const code = `const releaseNotes = ${JSON.stringify('import and help '.repeat(18))}`
const output = Array.from({ length: 30 }, (_, i) => `Checked document ${i + 1}: review complete`).join('\n')
const entries = [
  { id: 1, kind: 'pi.user', model: [{ role: 'user', content: 'Check the release notes, please.' }] },
  {
    id: 2,
    kind: 'pi.assistant',
    model: [
      {
        role: 'assistant',
        content: [
          {
            type: 'toolCall',
            id: 'run',
            name: 'cli_turn',
            arguments: { cli: 'claude', model: 'default' },
          },
        ],
      },
    ],
  },
  {
    id: 3,
    kind: 'pi.toolResult',
    model: [
      {
        role: 'toolResult',
        toolCallId: 'run',
        toolName: 'cli_turn',
        details: { transcript: output },
      },
    ],
  },
  {
    id: 4,
    kind: 'pi.assistant',
    model: [
      {
        role: 'assistant',
        content: [{ type: 'text', text: `${prose.repeat(5)}\n\n\`\`\`js\n${code}\n\`\`\`\n\n${prose.repeat(32)}` }],
      },
    ],
  },
]

async function install(
  page,
  { role = 'owner', owner = meta.owner, questions = [], suggestions, members = [], live = {} } = {},
) {
  await page.addInitScript(
    ({ path, entries, live }) => {
      const Real = window.EventSource
      window.EventSource = function EventSource(url, init) {
        if (!String(url).endsWith(path)) return new Real(url, init)
        const source = { readyState: 1, close() {} }
        setTimeout(() => {
          source.onopen?.(new Event('open'))
          source.onmessage?.({ data: JSON.stringify({ type: 'value', value: { entries, docs: { 'pi.live': live } } }) })
        }, 0)
        return source
      }
    },
    { path: `${base}/1/events`, entries, live },
  )
  await page.route(`**${base}`, (route) => route.fulfill({ json: { conversations: [{ ...meta, role }] } }))
  await page.route(`**${base}/1`, (route) => route.fulfill({ json: { ...meta, role, owner } }))
  await page.route(`**${base}/1/model`, (route) => route.fulfill({ json: model }))
  await page.route(`**${base}/1/suggestions`, (route) =>
    route.fulfill({ json: { suggestions: suggestions ?? [], archived: false } }),
  )
  await page.route(`**${base}/1/members`, (route) => route.fulfill({ json: { members, viewing: [] } }))
  await page.route(`**${base}/1/cli-permissions`, (route) => route.fulfill({ json: { requests: questions } }))
  await page.route('**/api/workspaces/1/models', (route) =>
    route.fulfill({
      json: {
        providers: [
          {
            provider: model.provider,
            name: 'Claude Code',
            scope: 'workspace',
            models: [{ id: 'default', name: 'Default' }],
          },
        ],
      },
    }),
  )
}

function measure(page) {
  return page.locator('.ui-chat:visible').evaluate((chat) => {
    const size = (selector) => chat.querySelector(selector).getBoundingClientRect()
    const inside = (els, outer) => els.every(({ left, right }) => left >= outer.left - 1 && right <= outer.right + 1)
    const controls = [...chat.querySelectorAll('.ui-chat-toolbar button')]
      .map((el) => el.getBoundingClientRect())
      .filter((rect) => rect.width > 0)
    const pre = chat.querySelector('.ui-chat-markdown pre')
    return {
      pane: chat.clientWidth,
      column: size('.ui-chat-column').width,
      prose: size('.ui-chat-markdown p').width,
      codeScrolls: pre.scrollWidth > pre.clientWidth,
      composer: size('.ui-chat-composer-column').width,
      transcript: size('.ui-chat-transcript').height,
      controlsFit: inside(controls, size('.ui-chat-box')),
      touchSize: Math.min(...controls.map((rect) => Math.min(rect.width, rect.height))),
      sendAtEnd: Math.abs(size('.ui-chat-send').right - size('.ui-chat-box').right),
      overflow: document.documentElement.scrollWidth - document.documentElement.clientWidth,
    }
  })
}

const sizes = [
  [320, 568],
  [390, 844],
  [844, 390],
  [820, 1100],
  [1280, 720],
  [1440, 900],
  [1920, 1080],
  [2560, 1080],
  [3440, 1440],
]

async function capture(page, name) {
  if (process.env.TASKTO_CHAT_CAPTURES) {
    await page.screenshot({ path: join(process.env.TASKTO_CHAT_CAPTURES, `${name}.png`), animations: 'disabled' })
  }
}

scenario(
  'conversations reflow across the screen matrix with readable prose and usable composer controls',
  async (s) => {
    const { page } = s
    await setUp(s)
    await install(page)
    for (const [width, height] of sizes) {
      await page.setViewportSize({ width, height })
      await page.goto(path)
      await page.locator('.ui-chat-markdown pre').waitFor()
      await page.getByRole('button', { name: 'Model' }).waitFor()
      const m = await measure(page)
      assert.ok(m.transcript > 100, `${width}×${height}: transcript ${m.transcript}px`)
      assert.ok(m.controlsFit, `${width}×${height}: a composer control is outside the box`)
      assert.ok(m.sendAtEnd <= 12, `${width}×${height}: Send is ${m.sendAtEnd}px from the edge`)
      assert.ok(m.prose <= 761 && Math.abs(m.composer - Math.min(m.column, 1040)) < 1.5)
      assert.equal(m.overflow, 0, `${width}×${height}: page scrolls sideways`)
      if (width <= 390) assert.ok(m.codeScrolls, 'long code scrolls within the block')
      if (width >= 1920) assert.ok(m.column > 1000, 'supporting work uses the wide pane')
      await page.locator('.ui-chat-transcript').evaluate((el) => {
        el.scrollTop = 0
      })
      await capture(page, `thread-${width}x${height}`)
    }

    const summary = page.locator('.ui-chat-tool .ui-disclosure-button').first()
    await summary.focus()
    await page.keyboard.press('Enter')
    const work = page.getByRole('region', { name: /^Steps:/ })
    await work.waitFor()
    assert.ok((await work.boundingBox()).width <= 761, 'the work keeps the reading width')
    const raw = work.locator('.ui-disclosure[data-look="text"] .ui-disclosure-button').first()
    await raw.focus()
    await page.keyboard.press('Enter')
    const region = page.getByRole('region', { name: /^Output:/ })
    await region.and(page.locator('[tabindex="0"]')).waitFor()
    await page.keyboard.press('Tab')
    assert.equal(await region.evaluate((el) => el === document.activeElement), true)
    await page.keyboard.press('PageDown')
    await page.waitForFunction(() => document.activeElement.scrollTop > 0)
    await capture(page, 'thread-output-3440')

    const input = page.getByRole('region', { name: /^Details:/ })
    await input.waitFor()
    assert.equal(await input.evaluate((el) => el.tabIndex), -1, 'short details need no extra tab stop')
  },
)

scenario(
  'a desk split switches only the local conversation layout and keeps the draft, focus and transcript',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    await install(page)
    const desk = '/api/workspaces/1/desks/main'
    const { version } = await api(context, 'GET', desk)
    await api(context, 'PUT', `${desk}/layout`, {
      version,
      layout: {
        v: 1,
        focus: 'left',
        root: {
          split: 'row',
          sizes: [0.5, 0.5],
          children: [
            { group: 'left', active: 'chat', tabs: [{ id: 'chat', path }] },
            { group: 'right', active: 'home', tabs: [{ id: 'home', path: '/w/1/home' }] },
          ],
        },
      },
    })
    await page.goto(path)
    const chat = page.locator('[data-pane="left"]')
    const list = chat.locator('.ui-chat-list')
    await list.waitFor()
    const box = chat.getByRole('combobox', { name: 'Message' })
    await box.fill('Finish this draft after reading')
    await chat.locator('.ui-chat-markdown').first().waitFor()
    await chat.locator('.ui-chat-transcript').evaluate((el) => {
      el.scrollTop = 0
    })
    const original = await box.elementHandle()
    await page.setViewportSize({ width: 1280, height: 720 })
    await list.waitFor({ state: 'hidden' })
    await chat.getByRole('link', { name: 'All conversations' }).waitFor()
    assert.equal(await original.evaluate((el) => el.isConnected && el === document.activeElement), true)
    assert.equal(await box.inputValue(), 'Finish this draft after reading')
    assert.ok(await chat.locator('.ui-chat-transcript').evaluate((el) => el.scrollTop < 2))
    const m = await measure(page)
    assert.ok(m.controlsFit && m.pane < 600 && m.overflow === 0)
    await capture(page, 'thread-narrow-split')
    await page.setViewportSize({ width: 1600, height: 900 })
    await list.waitFor()
    assert.equal(await original.evaluate((el) => el.isConnected && el === document.activeElement), true)

    await page.setViewportSize({ width: 1280, height: 720 })
    await chat.getByRole('link', { name: 'All conversations' }).click()
    await list.getByRole('link', { name: meta.title }).click()
    await box.waitFor()
    assert.equal(await box.inputValue(), 'Finish this draft after reading')
  },
  { viewport: { width: 1600, height: 900 } },
)

scenario(
  'a short conversation keeps the voice panel and the written draft reachable',
  async (s) => {
    const { page } = s
    await setUp(s)
    await install(page)
    await page.route('**/api/workspaces/1/dictation', (route) =>
      route.fulfill({ json: { engine: 'local', max_seconds: 120 } }),
    )
    await page.goto(path)
    const box = page.getByRole('combobox', { name: 'Message' })
    await box.fill('Keep this draft')
    const voice = page.getByRole('button', { name: 'Talk to the agent' })
    await voice.click()
    const record = page.getByRole('button', { name: 'Record voice message' })
    await record.click({ trial: true })
    await record.focus()
    assert.equal(await record.evaluate((el) => el === document.activeElement), true)
    const reach = await record.boundingBox()
    assert.ok(reach.y >= 0 && reach.y + reach.height <= 390)
    await capture(page, 'thread-voice-landscape')
    await voice.click()
    await record.waitFor({ state: 'hidden' })
    assert.equal(await box.inputValue(), 'Keep this draft')
  },
  { viewport: { width: 844, height: 390 } },
)

scenario(
  'a shared read-only conversation gives the narrow pane to the transcript',
  async (s) => {
    const { page } = s
    await setUp(s)
    await install(page, { role: 'viewer' })
    await page.goto(path)
    const transcript = page.locator('.ui-chat-transcript')
    await transcript.locator('.ui-chat-markdown pre').waitFor()
    assert.equal(await page.locator('.ui-chat-composer').count(), 0)
    assert.equal(await page.getByRole('button', { name: 'Talk to the agent' }).count(), 0)
    assert.ok((await transcript.boundingBox()).height > 300)
    await capture(page, 'thread-viewer-phone')
  },
  { viewport: { width: 320, height: 568 }, touch: true },
)

const waiting = (author) =>
  Array.from({ length: 5 }, (_, i) => ({ id: i + 1, author, content: `${i + 1}. ${prose.repeat(3)}` }))
const members = [{ user: { id: 9, name: 'Rita' }, role: 'viewer', added_at: meta.created_at }]

const visibleHeight = (page, selector) =>
  page.evaluate((selector) => {
    const el = document.querySelector(selector)
    const box = el.getBoundingClientRect()
    let top = Math.max(box.top, 0)
    let bottom = Math.min(box.bottom, window.innerHeight)
    for (let up = el.parentElement; up; up = up.parentElement) {
      if (getComputedStyle(up).overflowY === 'visible') continue
      const outer = up.getBoundingClientRect()
      top = Math.max(top, outer.top)
      bottom = Math.min(bottom, outer.bottom)
    }
    return Math.round(bottom - top)
  }, selector)

for (const [width, height] of [
  [320, 568],
  [320, 400],
]) {
  scenario(
    `waiting suggestions leave room to read the chat at ${width} by ${height}`,
    async (s) => {
      const { page } = s
      await setUp(s)
      const transcript = page.locator('.ui-chat-transcript')
      const got = {}
      const open = async (name, options) => {
        await page.unrouteAll()
        await install(page, options)
        await page.goto(path)
        await transcript.locator('.ui-chat-markdown pre').waitFor()
        if (options.suggestions) await page.locator('.ui-chat-suggest-line button').waitFor()
        await page.waitForTimeout(200)
        got[name] = await visibleHeight(page, '.ui-chat-transcript')
        await capture(page, `suggestions-${name}-${height}`)
      }
      await open('reader', { role: 'viewer', suggestions: waiting(1), members })
      await page.getByRole('button', { name: 'Suggest a message to Ana' }).tap()
      await page.getByRole('list', { name: 'Your suggestions' }).waitFor()
      await capture(page, `suggestions-reader-open-${height}`)
      await open('none', { members })
      const longName = { id: 1, name: 'Ana Carolina de Albuquerque Montenegro' }
      await open('owner', { suggestions: waiting(9), members, owner: longName })
      await page.getByRole('button', { name: 'Review', exact: true }).tap()
      const send = page.getByRole('button', { name: /^Send suggestion 1 from Rita/ })
      await send.click({ trial: true })
      await capture(page, `suggestions-owner-open-${height}`)
      assert.ok(got.reader >= (height > 500 ? 300 : 130), JSON.stringify(got))
      assert.ok(got.owner >= got.none - (height > 500 ? 60 : 12), JSON.stringify(got))
    },
    { viewport: { width, height }, touch: true },
  )
}

scenario(
  'a window that turns low keeps the transcript, the message box and Stop, with the suggestions open and closed',
  async (s) => {
    const { page } = s
    await setUp(s)
    await install(page, { suggestions: waiting(9), members, live: { run: { id: 1 } } })
    await page.goto(path)
    const box = page.getByRole('combobox', { name: 'Message' })
    const stop = page.getByRole('button', { name: 'Stop', exact: true })
    const review = page.getByRole('button', { name: 'Review', exact: true })
    await review.waitFor()
    await stop.waitFor()
    const all = async (name) => {
      await page.waitForTimeout(300)
      await capture(page, `suggestions-${name}`)
      const seen = await visibleHeight(page, '.ui-chat-transcript')
      assert.ok(seen >= 40, `${name}: ${seen}px of transcript`)
      for (const selector of ['.ui-chat-input', '.ui-chat-send']) {
        assert.ok((await visibleHeight(page, selector)) >= 24, `${name}: ${selector} is hidden`)
      }
    }
    await box.tap()
    await box.fill('My own draft')
    await all('tall-closed')
    await page.setViewportSize({ width: 390, height: 400 })
    await all('low-closed')
    assert.ok(await box.evaluate((el) => el === document.activeElement))
    await stop.click({ trial: true })

    await page.setViewportSize({ width: 390, height: 844 })
    await review.tap()
    const dialog = page.getByRole('dialog', { name: 'Suggested messages' })
    await dialog.waitFor()
    await page.setViewportSize({ width: 390, height: 400 })
    await all('low-open')
    await dialog.getByRole('button', { name: /^Edit suggestion 1 from Rita/ }).tap()
    const edit = dialog.getByRole('textbox')
    assert.ok(await edit.evaluate((el) => el === document.activeElement))
    await edit.fill('Changed')
    await page.keyboard.press('Escape')
    await dialog.waitFor({ state: 'detached' })
    assert.ok(await review.evaluate((el) => el === document.activeElement))
    assert.equal(await box.inputValue(), 'My own draft')
    await stop.click({ trial: true })
    await review.tap()
    assert.equal(await dialog.getByRole('textbox').inputValue(), 'Changed')
  },
  { viewport: { width: 390, height: 844 }, touch: true },
)

scenario(
  'Portuguese in RTL at a 200 percent reflow width keeps permission actions reachable above the keyboard',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    await api(context, 'PATCH', '/api/me', { locale: 'pt-BR' })
    const requests = Array.from({ length: 3 }, (_, i) => ({
      id: `request-${i}`,
      turn: 'c1-t1',
      cli: 'claude',
      tool: 'Bash',
      kind: 'command',
      input: code.repeat(3),
      asked_at: meta.created_at,
    }))
    await install(page, { questions: requests })
    const denied = []
    await page.route(`**${base}/1/cli-permissions/*`, (route) => {
      denied.push(route.request().postDataJSON())
      requests.shift()
      return route.fulfill({ status: 204 })
    })
    await page.goto(path)
    await page.locator('.ui-chat-question').first().waitFor()
    await page.locator('.ui-chat-input').fill('Minha mensagem')
    await page.evaluate(() => {
      const root = document.documentElement
      root.dir = 'rtl'
      root.dataset.keyboard = 'open'
      root.style.setProperty('--tt-viewport-h', '300px')
      root.style.setProperty('--tt-viewport-top', '0px')
    })
    const m = await measure(page)
    assert.equal(m.overflow, 0)
    assert.ok(m.controlsFit && m.touchSize >= 44, JSON.stringify(m))
    const question = page.locator('.ui-chat-question').first()
    const deny = question.getByRole('button', { name: 'Negar' })
    await deny.focus()
    const reach = await deny.boundingBox()
    assert.ok(reach.y >= 0 && reach.y + reach.height <= 300, JSON.stringify(reach))
    await capture(page, 'thread-permission-rtl-dark')
    await page.keyboard.press('Enter')
    assert.deepEqual(denied, [{ allow: false }])
    assert.equal(await page.locator('.ui-chat-input').inputValue(), 'Minha mensagem')
  },
  {
    viewport: { width: 390, height: 422 },
    touch: true,
    contextOptions: { isMobile: true, deviceScaleFactor: 2, colorScheme: 'dark', reducedMotion: 'reduce' },
  },
)
