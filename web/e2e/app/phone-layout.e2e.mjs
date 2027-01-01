import assert from 'node:assert/strict'
import { addExpense, api, focusOn, installExpenseTracker, openRecords, scenario, setUp } from '../support.mjs'

const meta = {
  id: 1,
  workspace_id: 1,
  title: 'Plans',
  archived_at: null,
  created_at: '2026-11-18T10:00:00.000Z',
  updated_at: '2026-11-18T10:00:00.000Z',
  cli_permissions: 'ask',
  origin: null,
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
}

const entry = (id, role, text) => ({
  id,
  kind: role === 'user' ? 'pi.user' : 'pi.assistant',
  model: [{ role, content: role === 'user' ? text : [{ type: 'text', text }] }],
})

async function mockConversation(page, { running = false } = {}) {
  await page.route(/\/api\/workspaces\/1\/conversations\/1$/, (route) => route.fulfill({ json: meta }))
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/members$/, (route) =>
    route.fulfill({ json: { members: [] } }),
  )
  await page.route(/\/api\/workspaces\/1\/models$/, (route) =>
    route.fulfill({
      json: {
        providers: [
          { provider: 'script', name: 'Script', scope: 'workspace', models: [{ id: 'Scripted', name: 'Scripted' }] },
        ],
      },
    }),
  )
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/model$/, (route) =>
    route.fulfill({ json: { provider: 'script', model_id: 'Scripted' } }),
  )
  const value = {
    entries: [entry(1, 'user', 'Hello'), entry(2, 'assistant', 'Hi there')],
    docs: { 'pi.live': running ? { run: { taskId: 3 } } : {} },
  }
  await page.addInitScript((value) => {
    const Real = window.EventSource
    window.EventSource = function EventSource(url, init) {
      if (!String(url).endsWith('/conversations/1/events')) return new Real(url, init)
      const source = { readyState: 0, close: () => clearTimeout(opening) }
      const opening = setTimeout(() => {
        source.readyState = 1
        source.onopen?.(new Event('open'))
        source.onmessage?.({ data: JSON.stringify({ type: 'value', value }) })
      }, 0)
      return source
    }
  }, value)
}

async function openConversation(s, { width, height, running = false }) {
  const { page } = s
  await setUp(s)
  await page.setViewportSize({ width, height })
  await mockConversation(page, { running })
  await page.goto('/w/1/conversations/1')
  await page.locator('.ui-chat-send').waitFor()
  await page.getByRole('button', { name: 'Model' }).waitFor()
  await page.waitForTimeout(200)
}

const toolbarRows = (page) =>
  page.evaluate(() => {
    const box = document.querySelector('.ui-chat-box').getBoundingClientRect()
    const buttons = [...document.querySelectorAll('.ui-chat-toolbar button')]
      .map((el) => ({ el, rect: el.getBoundingClientRect() }))
      .filter(({ rect }) => rect.width > 0)
      .sort((a, b) => a.rect.top + a.rect.height / 2 - (b.rect.top + b.rect.height / 2))
    const rows = []
    for (const item of buttons) {
      const center = item.rect.top + item.rect.height / 2
      const last = rows.at(-1)
      if (last && Math.abs(center - last.center) < 20) last.items.push(item)
      else rows.push({ center, items: [item] })
    }
    const send = document.querySelector('.ui-chat-send').getBoundingClientRect()
    const sendRow = rows.find((row) => row.items.some((item) => item.el.classList.contains('ui-chat-send')))
    return {
      rows: rows.length,
      touchTargets: buttons.every(({ rect }) => rect.width >= 44 && rect.height >= 44),
      overlap: rows.some(({ items }) =>
        items.some(({ rect }, i) =>
          items.slice(i + 1).some(({ rect: other }) => rect.left < other.right && other.left < rect.right),
        ),
      ),
      sendRowSize: sendRow.items.length,
      sendGapToEnd: box.right - send.right,
      sendInside: send.right <= box.right + 0.5 && send.left >= box.left - 0.5,
      overflow: document.documentElement.scrollWidth - document.documentElement.clientWidth,
    }
  })

for (const width of [320, 360, 393, 412]) {
  scenario(
    `the chat box keeps Send at the end of a row with other controls at ${width}px`,
    async (s) => {
      await openConversation(s, { width, height: 800 })
      assert.ok(await s.page.evaluate(() => matchMedia('(pointer: coarse)').matches), 'the touch controls are used')
      const m = await toolbarRows(s.page)
      assert.ok(m.touchTargets, 'each toolbar button has a 44px touch target')
      assert.equal(m.overlap, false, 'adjacent toolbar buttons overlap')
      assert.ok(m.sendInside, 'Send is inside the chat box')
      assert.ok(m.sendGapToEnd <= 12, `Send is ${m.sendGapToEnd}px from the end of the chat box`)
      assert.ok(m.sendRowSize >= 3, `Send shares its row with ${m.sendRowSize - 1} other control(s)`)
      assert.ok(m.rows <= (width >= 393 ? 1 : 2), `${m.rows} toolbar rows at ${width}px`)
      assert.equal(m.overflow, 0, 'the page scrolls sideways')
      if (width === 393) {
        const agent = 'Choose an agent for a new chat'
        await s.page.getByRole('button', { name: agent }).tap()
        const agents = s.page.getByRole('dialog', { name: agent })
        await agents.waitFor()
        await s.page.keyboard.press('Escape')
        await agents.waitFor({ state: 'hidden' })
        await s.page.getByRole('button', { name: 'Model' }).tap()
        const models = s.page.getByRole('menu')
        await models.waitFor()
        await s.page.keyboard.press('Escape')
        await models.waitFor({ state: 'hidden' })
        const attach = s.page.getByRole('button', { name: 'Attach files' })
        await attach.tap()
        const picker = s.page.getByRole('dialog', { name: 'Attach from My files' })
        await picker.getByText('No files available to attach').waitFor()
        await s.page.keyboard.press('Escape')
        await picker.waitFor({ state: 'hidden' })
        await focusOn(attach)
        await attach.tap()
        const [chooser] = await Promise.all([
          s.page.waitForEvent('filechooser'),
          picker.getByRole('button', { name: 'Upload from device' }).tap(),
        ])
        await chooser.setFiles({ name: 'phone.txt', mimeType: 'text/plain', buffer: Buffer.from('A phone upload') })
        await picker.waitFor({ state: 'hidden' })
        await s.page.getByText('The files are ready to send.').waitFor({ state: 'attached' })
      }
    },
    { touch: true, contextOptions: { isMobile: true } },
  )
}

scenario('in a short landscape window the chat box is compact and Send stays above the keyboard', async (s) => {
  const { page } = s
  await openConversation(s, { width: 844, height: 390 })
  const compact = await page.evaluate(() => ({
    box: document.querySelector('.ui-chat-box').getBoundingClientRect().height,
    transcript: document.querySelector('.ui-chat-transcript').getBoundingClientRect().height,
  }))
  assert.ok(compact.box <= 104, `the chat box is ${compact.box}px tall`)
  assert.ok(compact.transcript >= 150, `the transcript is ${compact.transcript}px tall`)
  await page.locator('.ui-chat-input').fill('A message while the keyboard is up')
  await page.evaluate(() => {
    const root = document.documentElement
    root.dataset.keyboard = 'open'
    root.style.setProperty('--tt-viewport-h', '170px')
    root.style.setProperty('--tt-viewport-top', '0px')
  })
  await page.waitForTimeout(200)
  const open = await page.evaluate(() => ({
    sendBottom: document.querySelector('.ui-chat-send').getBoundingClientRect().bottom,
    sendTop: document.querySelector('.ui-chat-send').getBoundingClientRect().top,
    inputTop: document.querySelector('.ui-chat-input').getBoundingClientRect().top,
    transcript: document.querySelector('.ui-chat-transcript').getBoundingClientRect().height,
    head: getComputedStyle(document.querySelector('.ui-chat-head-wrap')).display,
    bars: document.querySelectorAll('.desk-narrow-bar').length,
  }))
  assert.ok(open.sendTop >= 0 && open.sendBottom <= 170, `Send is at ${open.sendTop}–${open.sendBottom}px of 170px`)
  assert.ok(open.inputTop >= 0, 'the message box is on screen')
  assert.ok(open.transcript >= 40, `the transcript keeps ${open.transcript}px`)
  assert.equal(open.head, 'none')
  assert.equal(open.bars, 0, 'a desk with one tab draws no bar')
})

scenario('in a short landscape window the bar of a desk with two tabs hides while the keyboard is up', async (s) => {
  const { page, context } = s
  await openConversation(s, { width: 844, height: 390 })
  const desk = await api(context, 'GET', '/api/workspaces/1/desks/main')
  await api(context, 'PUT', '/api/workspaces/1/desks/main/layout', {
    version: desk.version,
    layout: {
      v: 1,
      focus: 'g',
      root: {
        group: 'g',
        active: 'a',
        tabs: [
          { id: 'a', path: '/w/1/conversations/1' },
          { id: 'b', path: '/w/1/home' },
        ],
      },
    },
  })
  await page.reload()
  await page.locator('.desk-narrow-bar').waitFor()
  assert.notEqual(
    await page.evaluate(() => getComputedStyle(document.querySelector('.desk-narrow-bar')).display),
    'none',
  )
  await page.evaluate(() => {
    document.documentElement.dataset.keyboard = 'open'
  })
  assert.equal(await page.evaluate(() => getComputedStyle(document.querySelector('.desk-narrow-bar')).display), 'none')
})

scenario('in a short landscape window an app has one row of header buttons and its records are rows', async (s) => {
  const { page, context } = s
  await setUp(s)
  await installExpenseTracker({ page, context })
  for (const [what, amount] of [
    ['Checked the landscape layout of the records page with a long line of text to see how it wraps', 12],
    ['Lunch', 20],
  ])
    await addExpense(page, { what, amount })
  await page.setViewportSize({ width: 844, height: 390 })
  await page.waitForTimeout(300)
  const header = await page.evaluate(() => {
    const actions = [...document.querySelectorAll('.ui-page-header-actions > *')].filter(
      (el) => el.getBoundingClientRect().width > 0,
    )
    return {
      count: actions.length,
      tops: [...new Set(actions.map((el) => Math.round(el.getBoundingClientRect().top / 8)))].length,
      more: Boolean(document.querySelector('.ui-page-header-actions [aria-label="More actions"]')),
    }
  })
  assert.ok(header.count >= 2, `${header.count} header buttons`)
  assert.equal(header.tops, 1, 'the header buttons wrap')
  assert.ok(header.more, 'the extra ways to open the app are in the menu')
  await openRecords(page)
  await page.locator('.ui-rows').waitFor()
  assert.equal(await page.locator('.ui-table').count(), 0, 'the records are a table')
  assert.equal(await page.locator('.ui-rows .ui-row').count(), 2)
})

const microphone = () => {
  navigator.mediaDevices.getUserMedia = async () => {
    const audio = new AudioContext()
    await audio.resume()
    const tone = audio.createOscillator()
    const out = audio.createMediaStreamDestination()
    tone.connect(out)
    tone.start()
    return out.stream
  }
}

const layoutIn = (page, container, parts) =>
  page.evaluate(
    ({ container, parts }) => {
      const within = (rect, outer) =>
        rect.left >= outer.left - 0.5 &&
        rect.right <= outer.right + 0.5 &&
        rect.top >= outer.top - 0.5 &&
        rect.bottom <= outer.bottom + 0.5
      const meet = (a, b) =>
        a.left < b.right - 0.5 && b.left < a.right - 0.5 && a.top < b.bottom - 0.5 && b.top < a.bottom - 0.5
      const shortened = (el) => el.scrollWidth > el.clientWidth
      const reached = (el, rect) =>
        [
          [rect.left + 4, rect.top + rect.height / 2],
          [rect.left + rect.width / 2, rect.top + rect.height / 2],
          [rect.right - 4, rect.top + rect.height / 2],
        ].every(([x, y]) => el.contains(document.elementFromPoint(x, y)))
      const box = document.querySelector('.ui-chat-box').getBoundingClientRect()
      const root = document.querySelector(container)
      const shown = [...root.querySelectorAll(['button', ...parts].join())]
        .map((el) => ({
          el,
          name: el.getAttribute('aria-label') || el.textContent.trim() || el.className || 'level bar',
          rect: el.getBoundingClientRect(),
        }))
        .filter(({ rect }) => rect.width > 0)
      const buttons = shown.filter(({ el }) => el.matches('button'))
      return {
        containerInside: within(root.getBoundingClientRect(), box),
        buttons: buttons.map(({ name }) => name),
        parts: parts.map((part) => root.querySelectorAll(part).length),
        outside: shown.filter(({ rect }) => !within(rect, box)).map(({ name }) => name),
        cut: buttons
          .filter(
            ({ el, rect }) => [el, ...el.querySelectorAll('.ui-button-label')].some(shortened) || !reached(el, rect),
          )
          .map(({ name }) => name),
        overlap: shown.flatMap((one, i) =>
          shown
            .slice(i + 1)
            .filter((other) => meet(one.rect, other.rect))
            .map((other) => `${one.name} and ${other.name}`),
        ),
        overflow: document.documentElement.scrollWidth - document.documentElement.clientWidth,
      }
    },
    { container, parts },
  )

function assertFits(m, what) {
  assert.ok(m.containerInside, `${what} is inside the chat box`)
  assert.deepEqual(m.outside, [], `${what}: outside the chat box`)
  assert.deepEqual(m.cut, [], `${what}: buttons cut off or covered`)
  assert.deepEqual(m.overlap, [], `${what}: overlapping`)
  assert.equal(m.overflow, 0, `${what}: the page scrolls sideways`)
}

for (const width of [320, 360, 412]) {
  scenario(
    `while a run is active, every chat box control stays inside the box at ${width}px, before dictation and while it records`,
    async (s) => {
      const { page } = s
      await page.addInitScript(microphone)
      await page.route('**/api/workspaces/1/dictation', (route) =>
        route.fulfill({ json: { engine: 'local', max_seconds: 600 } }),
      )
      await page.route('**/api/workspaces/1/dictation/warm', (route) => route.fulfill({ json: {} }))
      await openConversation(s, { width, height: 800, running: true })
      const mic = page.getByRole('button', { name: 'Dictate into the message box' })
      await mic.waitFor()
      const toolbar = await layoutIn(page, '.ui-chat-toolbar', [])
      assert.ok(toolbar.buttons.length >= 7, `${toolbar.buttons.length} controls in the toolbar`)
      for (const name of ['Dictate into the message box', 'Stop', 'Send']) {
        assert.ok(toolbar.buttons.includes(name), `${name} is in the toolbar: ${toolbar.buttons}`)
      }
      assertFits(toolbar, 'the toolbar')

      await mic.click()
      await page.getByRole('timer').waitFor()
      await page.waitForFunction(() =>
        [...document.querySelectorAll('.ui-voice-level > span')].some((bar) => bar.offsetHeight > 12),
      )
      const panel = await layoutIn(page, '.ui-dictation-panel', ['[role="timer"]', '.ui-voice-level > span'])
      assert.deepEqual(panel.buttons, ['Cancel', 'Turn into text'])
      assert.equal(panel.parts[0], 1, 'the clock is in the panel')
      assert.ok(panel.parts[1] > 1, 'the level is in the panel')
      assertFits(panel, 'the dictation panel')
    },
    { touch: true, contextOptions: { isMobile: true } },
  )
}

scenario(
  'in a short landscape window with the keyboard open, the rename form stays and the header does not',
  async (s) => {
    const { page } = s
    await openConversation(s, { width: 844, height: 390 })
    await page.evaluate(() => {
      const root = document.documentElement
      root.dataset.keyboard = 'open'
      root.style.setProperty('--tt-viewport-h', '170px')
      root.style.setProperty('--tt-viewport-top', '0px')
    })
    await page.waitForTimeout(200)
    assert.equal(await page.locator('.ui-chat-head-wrap').evaluate((el) => getComputedStyle(el).display), 'none')
    await page.evaluate(() => {
      document.documentElement.removeAttribute('data-keyboard')
    })
    await page.locator('.ui-chat-head').getByRole('button', { name: 'Plans' }).click()
    const field = page.getByRole('textbox', { name: 'Title' })
    await field.waitFor()
    await page.evaluate(() => {
      document.documentElement.dataset.keyboard = 'open'
    })
    await page.waitForTimeout(200)
    const rect = async (locator) =>
      locator.evaluate((el) => {
        const r = el.getBoundingClientRect()
        return {
          display: getComputedStyle(el.closest('.ui-chat-head-wrap')).display,
          top: r.top,
          bottom: r.bottom,
          width: r.width,
        }
      })
    for (const locator of [
      field,
      page.getByRole('button', { name: 'Save', exact: true }),
      page.getByRole('button', { name: 'Cancel', exact: true }),
    ]) {
      const r = await rect(locator)
      assert.notEqual(r.display, 'none', 'the header with the rename form is shown')
      assert.ok(r.width > 0 && r.top >= 0 && r.bottom <= 170, `a rename control is at ${r.top}–${r.bottom}px of 170px`)
    }
    await page.getByRole('button', { name: 'Cancel', exact: true }).click()
    assert.equal(await page.locator('.ui-chat-head-wrap').evaluate((el) => getComputedStyle(el).display), 'none')
  },
)
