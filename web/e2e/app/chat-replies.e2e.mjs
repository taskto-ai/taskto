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
