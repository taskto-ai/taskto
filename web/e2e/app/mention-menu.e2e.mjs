import assert from 'node:assert/strict'
import { scenario, setUp } from '../support.mjs'

const LONG = `${'x'.repeat(90)}/${'y'.repeat(60)}.md`

const meta = {
  id: 1,
  workspace_id: 1,
  title: 'Plans',
  archived_at: null,
  created_at: '2026-11-18T10:00:00.000Z',
  updated_at: '2026-11-18T10:00:00.000Z',
  cli_permissions: 'ask',
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
}

const results = [
  {
    space_id: 3,
    space_name: 'Team',
    path: LONG,
    title: LONG,
    snippet: [],
    score: 1,
    match: 'text',
    version: 'v',
    commit: 'c',
  },
  {
    space_id: 3,
    space_name: 'Team',
    path: 'notes/plan.md',
    title: 'Quarterly plan',
    snippet: [],
    score: 1,
    match: 'text',
    version: 'v',
    commit: 'c',
  },
]

async function open(s, { width, root, dir }) {
  const { page } = s
  await setUp(s)
  await page.setViewportSize({ width, height: 640 })
  await page.route(/\/api\/workspaces\/1\/conversations\/1$/, (route) => route.fulfill({ json: meta }))
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/members$/, (route) =>
    route.fulfill({ json: { members: [] } }),
  )
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/model$/, (route) =>
    route.fulfill({ json: { provider: 'script', model_id: 'm' } }),
  )
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/events$/, (route) =>
    route.fulfill({
      status: 200,
      headers: { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-store' },
      body: `data: ${JSON.stringify({ type: 'value', value: { entries: [], docs: { 'pi.live': {} } } })}\n\n`,
    }),
  )
  await page.route(/\/api\/workspaces\/1\/search\?/, (route) => route.fulfill({ json: { results } }))
  await page.route(/\/api\/workspaces\/1\/search\/conversations\?/, (route) =>
    route.fulfill({
      json: {
        results: [
          { conversation_id: 5, title: 'Short', archived: false, updated_at: '2026-12-01T10:00:00Z', snippet: [] },
        ],
      },
    }),
  )
  await page.goto('/w/1/conversations/1')
  await page.locator('.ui-chat-composer').waitFor()
  await page.evaluate(
    ({ px, direction }) => {
      document.documentElement.style.setProperty('font-size', `${px}px`)
      document.documentElement.dir = direction
    },
    { px: root, direction: dir },
  )
}

for (const width of [320, 390, 1000]) {
  for (const root of [16, 20]) {
    for (const dir of ['ltr', 'rtl']) {
      scenario(
        `the @ menu stays inside the screen at ${width}px with a ${root}px root font, ${dir}`,
        async (s) => {
          const { page } = s
          await open(s, { width, root, dir })
          const box = page.getByRole('combobox', { name: 'Message' })
          await box.fill('@qu')
          const listbox = page.getByRole('listbox')
          await listbox.waitFor()
          await page.getByRole('option').nth(2).waitFor()
          const m = await page.evaluate(() => {
            const menu = document.querySelector('[role=listbox]')
            const r = menu.getBoundingClientRect()
            const options = [...menu.querySelectorAll('[role=option]')].map((o) => {
              const b = o.getBoundingClientRect()
              return { left: b.left, right: b.right, top: b.top, bottom: b.bottom, height: b.height }
            })
            return {
              left: r.left,
              right: r.right,
              top: r.top,
              bottom: r.bottom,
              width: window.innerWidth,
              height: window.innerHeight,
              scroll: document.documentElement.scrollWidth - document.documentElement.clientWidth,
              menuScroll: menu.scrollWidth - menu.clientWidth,
              options,
              coarse: matchMedia('(pointer: coarse)').matches,
            }
          })
          assert.ok(m.left >= -0.5 && m.right <= m.width + 0.5, `the menu is at ${m.left}..${m.right} of ${m.width}px`)
          assert.ok(
            m.top >= -0.5 && m.bottom <= m.height + 0.5,
            `the menu is at ${m.top}..${m.bottom} of ${m.height}px`,
          )
          assert.equal(m.scroll, 0, 'the page scrolls sideways')
          assert.equal(m.menuScroll, 0, 'the menu scrolls sideways')
          for (const o of m.options) {
            assert.ok(o.left >= m.left - 0.5 && o.right <= m.right + 0.5, 'an option leaves the menu')
            if (m.coarse) assert.ok(o.height >= 44, `a touch option is ${o.height}px tall`)
          }
          await box.press('Escape')
          assert.equal(await listbox.count(), 0, 'Escape closes the menu')
          assert.equal(await page.evaluate(() => document.activeElement?.id), await box.getAttribute('id'))
        },
        { touch: width < 1000 },
      )
    }
  }
}

scenario('a sent message shows a chosen document and card as chips, not as links', async (s) => {
  const { page } = s
  await setUp(s)
  const doc = '[notes/plan.md](/w/1/knowledge/3%3Anotes%2Fplan.md)'
  const card = '[Fix login](/w/1/boards/3%3A4%3A9)'
  const entries = [{ id: 1, kind: 'pi.user', model: [{ role: 'user', content: `read ${doc} and ${card}` }] }]
  await page.route(/\/api\/workspaces\/1\/conversations\/1$/, (route) => route.fulfill({ json: meta }))
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/members$/, (route) =>
    route.fulfill({ json: { members: [] } }),
  )
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/model$/, (route) =>
    route.fulfill({ json: { provider: 'script', model_id: 'm' } }),
  )
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/events$/, (route) =>
    route.fulfill({
      status: 200,
      headers: { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-store' },
      body: `data: ${JSON.stringify({ type: 'value', value: { entries, docs: { 'pi.live': {} } } })}\n\n`,
    }),
  )
  await page.goto('/w/1/conversations/1')
  const bubble = page.locator('.ui-chat-msg[data-role="user"] .ui-chat-msg-text')
  await bubble.waitFor()
  assert.equal(await bubble.locator('.ui-chat-sent-chip').count(), 2)
  const text = await bubble.innerText()
  assert.ok(text.includes('notes/plan.md') && text.includes('Fix login'))
  assert.ok(!text.includes(']('), `the raw link shows: ${text}`)
})
