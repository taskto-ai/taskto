import assert from 'node:assert/strict'
import { scenario, setUp } from '../support.mjs'

const F = '```'
const conversation = {
  id: 1,
  workspace_id: 1,
  title: 'Plans',
  archived_at: null,
  created_at: '2026-12-14T10:00:00.000Z',
  updated_at: '2026-12-14T10:00:00.000Z',
  cli_permissions: 'ask',
  origin: null,
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
}
const cells = Array.from({ length: 12 }, (_, i) => `a_long_column_${i}`)
const TABLE = [cells, cells.map(() => '---'), cells].map((row) => `| ${row.join(' | ')} |`).join('\n')
const REPLY = [
  '# Plan',
  `${F}ts\nconst wide = '${'a long line '.repeat(40)}'\n${F}`,
  '> [!WARNING]\n> Stop the old server first.',
  TABLE,
  `${F}nobody-knows\nplain\n${F}`,
].join('\n\n')

async function open(s, text) {
  const { page } = s
  await setUp(s)
  const value = {
    entries: [
      { id: 1, kind: 'pi.user', model: [{ role: 'user', content: 'Plan it' }] },
      { id: 2, kind: 'pi.assistant', model: [{ role: 'assistant', content: [{ type: 'text', text }] }] },
    ],
    docs: { 'pi.live': {} },
  }
  await page.route(/\/conversations\/1$/, (route) => route.fulfill({ json: conversation }))
  await page.route(/\/conversations\/1\/model$/, (route) =>
    route.fulfill({ json: { provider: 'script', model_id: 'a-model' } }),
  )
  await page.route(/\/conversations\/1\/events$/, (route) =>
    route.fulfill({
      status: 200,
      headers: { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-store' },
      body: `data: ${JSON.stringify({ type: 'value', value })}\n\n`,
    }),
  )
  await page.goto('/w/1/conversations/1')
  await page.locator('.ui-chat-markdown .ui-code').first().waitFor()
}

for (const [width, touch] of [
  [390, true],
  [1440, false],
]) {
  scenario(
    `a reply’s code is highlighted, copied and scrolled with the keyboard, at ${width}px`,
    async (s) => {
      const { page, context } = s
      await context.grantPermissions(['clipboard-read', 'clipboard-write'])
      await page.setViewportSize({ width, height: 900 })
      await open(s, REPLY)
      const code = page.getByRole('figure', { name: 'TypeScript code' })
      const keyword = code.locator('[data-look="keyword"]')
      await keyword.waitFor()
      const colours = []
      for (const colorScheme of ['light', 'dark']) {
        await page.emulateMedia({ colorScheme })
        colours.push(await keyword.evaluate((el) => getComputedStyle(el).color))
      }
      assert.notEqual(colours[0], colours[1], 'the colours follow the theme')

      const copy = code.getByRole('button', { name: 'Copy code' })
      const size = await copy.boundingBox()
      if (touch) assert.ok(size.width >= 44 && size.height >= 44, `the copy button is ${size.width}×${size.height}`)
      await copy.focus()
      await page.keyboard.press('Enter')
      await code.getByRole('button', { name: 'Copied' }).waitFor()
      assert.match(await page.evaluate(() => navigator.clipboard.readText()), /^const wide = 'a long line .*'$/)

      await page.keyboard.press('Tab')
      const region = page.getByRole('region', { name: 'TypeScript code' })
      assert.equal(await region.evaluate((el) => el === document.activeElement), true)
      await page.keyboard.press('ArrowRight')
      await page.waitForFunction(() => document.activeElement.scrollLeft > 0)
      await page.keyboard.press('Tab')
      const table = page.getByRole('region', { name: 'Table' })
      assert.equal(await table.evaluate((el) => el === document.activeElement), true)

      await page.locator('.ui-chat-markdown .ui-notice', { hasText: 'Stop the old server first.' }).waitFor()
      assert.equal(await page.getByRole('figure', { name: 'nobody-knows code' }).locator('.ui-code-part').count(), 0)
      const overflow = await page.evaluate(
        () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
      )
      assert.equal(overflow, 0, 'the page scrolls sideways')
    },
    { touch },
  )
}

scenario('in a right-to-left language code still reads and fades from the left', async (s) => {
  const { page } = s
  await page.setViewportSize({ width: 390, height: 900 })
  await open(s, REPLY)
  await page.evaluate(() => {
    document.documentElement.dir = 'rtl'
    document.documentElement.lang = 'ar'
  })
  const m = await page.evaluate(() => {
    const box = (selector) => document.querySelector(selector).getBoundingClientRect()
    const pre = document.querySelector('.ui-code-body')
    return {
      direction: getComputedStyle(pre).direction,
      code: getComputedStyle(pre).maskImage,
      table: getComputedStyle(document.querySelector('.ui-prose-table')).maskImage,
      language: box('.ui-code-language').left,
      copy: box('.ui-code-head button').left,
    }
  })
  assert.equal(m.direction, 'ltr')
  assert.match(m.code, /to right|90deg/)
  assert.match(m.table, /to left|270deg/)
  assert.ok(m.copy < m.language, 'the copy button is at the inline end')
})

async function stream(s) {
  const { page } = s
  await setUp(s)
  await page.addInitScript(() => {
    const Real = window.EventSource
    const live = []
    window.EventSource = function EventSource(url, init) {
      if (!String(url).endsWith('/conversations/1/events')) return new Real(url, init)
      const source = { readyState: 1, close() {} }
      live.push(source)
      setTimeout(() => source.onopen?.(new Event('open')), 0)
      return source
    }
    window.__emit = (value) => {
      for (const source of live) source.onmessage?.({ data: JSON.stringify({ type: 'value', value }) })
    }
  })
  await page.route(/\/conversations\/1$/, (route) => route.fulfill({ json: conversation }))
  await page.route(/\/conversations\/1\/model$/, (route) =>
    route.fulfill({ json: { provider: 'script', model_id: 'a-model' } }),
  )
  await page.goto('/w/1/conversations/1')
  await page.locator('.ui-chat-box').waitFor()
  const asked = { id: 1, kind: 'pi.user', model: [{ role: 'user', content: 'Plan it' }] }
  const message = (text) => ({ role: 'assistant', content: [{ type: 'text', text }] })
  const emit = (value) => page.evaluate((v) => window.__emit(v), value)
  return {
    write: (text) =>
      emit({
        entries: [asked],
        docs: { 'pi.live': { run: { taskId: 3 }, generation: { message: message(text) } } },
      }),
    save: (text) =>
      emit({ entries: [asked, { id: 2, kind: 'pi.assistant', model: [message(text)] }], docs: { 'pi.live': {} } }),
  }
}

scenario('a reply that is saved keeps the focus, the selection and the scroll of its code', async (s) => {
  const { page } = s
  const reply = await stream(s)
  const text = `Some words to select.\n\n${REPLY}`
  await reply.write(text)
  await page.locator('[data-look="keyword"]').waitFor()
  await page.evaluate(() => {
    const code = document.querySelector('.ui-code-body')
    code.focus()
    code.scrollLeft = 120
    document.getSelection().selectAllChildren(document.querySelector('.ui-chat-markdown p'))
    window.__code = code
  })
  await reply.save(text)
  await page.locator('.ui-chat-msg[data-role="assistant"]:not([aria-busy])').waitFor()
  const kept = await page.evaluate(() => ({
    same: document.querySelector('.ui-code-body') === window.__code,
    focused: document.activeElement === window.__code,
    scroll: window.__code.scrollLeft,
    selected: document.getSelection().toString(),
  }))
  assert.deepEqual(kept, { same: true, focused: true, scroll: 120, selected: 'Some words to select.' })
})

scenario(
  'a selection in code stays while the code grows and its fence closes, and colour comes after it',
  async (s) => {
    const { page } = s
    const reply = await stream(s)
    const start = '~~~js\nlet held = 1\n'
    const all = `${start}let more = 2\n`
    await reply.write(`~~~js\nlet first = 1\n~~~\n\n${start}`)
    await page.locator('[data-look="keyword"]').waitFor()
    await page.evaluate(() => {
      const text = document.querySelectorAll('.ui-code-lines')[1].firstChild
      document.getSelection().setBaseAndExtent(text, 4, text, 8)
    })
    const now = () =>
      page.evaluate(() => {
        const code = document.querySelectorAll('.ui-code-lines')[1]
        return {
          selected: document.getSelection().toString(),
          code: code.textContent,
          coloured: code.querySelector('.ui-code-part') !== null,
        }
      })
    const settle = () =>
      page.evaluate(() => new Promise((ok) => requestAnimationFrame(() => requestAnimationFrame(ok))))
    const code = 'let held = 1\nlet more = 2'
    for (const [text, shown] of [
      [`${start}let mo`, 'let held = 1\nlet mo'],
      [all, `${code}\n`],
      [`${all}~`, `${code}\n~`],
      [`${all}~~`, `${code}\n~~`],
      [`${all}~~~`, code],
      [`${all}~~~\n\nDone.`, code],
    ]) {
      await reply.write(`~~~js\nlet first = 1\n~~~\n\n${text}`)
      await settle()
      assert.deepEqual(await now(), { selected: 'held', code: shown, coloured: false })
    }
    await reply.save(`~~~js\nlet first = 1\n~~~\n\n${all}~~~\n\nDone.`)
    await settle()
    assert.deepEqual(await now(), { selected: 'held', code, coloured: false })
    await page.evaluate(() => document.getSelection().removeAllRanges())
    await page.waitForFunction(() => document.querySelectorAll('.ui-code-lines')[1].querySelector('.ui-code-part'))
    assert.deepEqual(await now(), { selected: '', code, coloured: true })
  },
)
