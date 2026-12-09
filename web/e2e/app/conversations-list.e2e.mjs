import assert from 'node:assert/strict'
import { scenario, setUp, TOUCH_TARGET } from '../support.mjs'

const LONG = 'a-very-long-unbroken-conversation-title-that-has-no-spaces-at-all-and-keeps-going-and-going'
const LONG_MODEL = 'a-model-with-an-unbroken-identifier-that-is-far-too-long-for-a-narrow-phone-list'

const row = (id, title, extra = {}) => ({
  id,
  workspace_id: 1,
  title,
  archived_at: null,
  created_at: '2026-12-01T10:00:00.000Z',
  updated_at: '2026-12-01T10:00:00.000Z',
  cli_permissions: 'ask',
  origin: null,
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
  running: false,
  pending_questions: 0,
  state_unknown: false,
  model: { provider: 'p', model_id: 'script-1' },
  ...extra,
})

const rows = [
  row(1, 'Plain'),
  row(2, LONG, { running: true, model: { provider: 'p', model_id: LONG_MODEL } }),
  row(3, LONG, { running: true, pending_questions: 3 }),
  row(4, 'Shared one', { role: 'viewer', owner: { id: 2, name: `Someone-${LONG}` } }),
]

scenario('New three times and a message leave one conversation', async (s) => {
  const { page } = s
  await setUp(s)
  let created = 0
  await page.route(/\/api\/workspaces\/1\/conversations$/, (route) => {
    if (route.request().method() === 'POST') {
      created++
      return route.fulfill({ status: 201, json: row(created, '') })
    }
    return route.fulfill({ json: { conversations: created ? [row(1, '')] : [] } })
  })
  await page.route(/\/api\/workspaces\/1\/conversations\/1$/, (route) => route.fulfill({ json: row(1, '') }))
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/members$/, (route) =>
    route.fulfill({ json: { members: [] } }),
  )
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/model$/, (route) =>
    route.fulfill({ json: { provider: 'p', model_id: 'script-1' } }),
  )
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/events$/, (route) =>
    route.fulfill({
      status: 200,
      headers: { 'Content-Type': 'text/event-stream' },
      body: 'data: {"type":"value","value":{"entries":[]}}\n\n',
    }),
  )
  await page.goto('/w/1/conversations')
  await page.route('**/api/workspaces/*/conversations/*/messages', (route) =>
    route.fulfill({ status: 202, json: { submission_id: 1 } }),
  )
  await page.getByRole('button', { name: 'New', exact: true }).click()
  await page.getByLabel('Message', { exact: true }).waitFor()
  await page.getByRole('button', { name: 'New', exact: true }).click()
  await page.getByRole('button', { name: 'New', exact: true }).click()
  await page.getByLabel('Message', { exact: true }).fill('Hello')
  await Promise.all([
    page.waitForResponse((response) => response.url().endsWith('/messages') && response.status() === 202),
    page.getByLabel('Message', { exact: true }).press('Enter'),
  ])
  assert.equal(await page.locator('.ui-chat-rows .ui-row').count(), 1)
  assert.equal(created, 1)
})

for (const dir of ['ltr', 'rtl']) {
  for (const [width, rootFont] of [
    [320, 20],
    [390, 16],
    [390, 20],
  ]) {
    scenario(
      `the conversation list at ${width}px, ${rootFont}px text, ${dir}: every row stays inside and is a touch target`,
      async (s) => {
        const { page } = s
        await setUp(s)
        await page.setViewportSize({ width, height: 800 })
        await page.route('**/api/workspaces/*/conversations', (route) => {
          if (route.request().method() !== 'GET') return route.continue()
          return route.fulfill({ json: { conversations: rows } })
        })
        await page.goto('/w/1/conversations')
        await page.locator('.ui-chat-rows .ui-row').first().waitFor()
        await page.evaluate(
          ([d, px]) => {
            document.documentElement.setAttribute('dir', d)
            document.documentElement.style.fontSize = `${px}px`
          },
          [dir, rootFont],
        )
        const found = await page.evaluate(() => {
          const list = document.querySelector('.ui-chat-list')
          const edge = list.getBoundingClientRect()
          const rowsFound = [...document.querySelectorAll('.ui-chat-rows .ui-row')].map((li) => {
            const box = li.getBoundingClientRect()
            const outside = [...li.querySelectorAll('*')]
              .filter((el) => {
                const b = el.getBoundingClientRect()
                return b.width > 0 && (b.right > box.right + 0.5 || b.left < box.left - 0.5)
              })
              .map((el) => el.className || el.tagName)
            return { height: box.height, left: box.left, right: box.right, outside }
          })
          const wide = [...list.querySelectorAll('*')]
            .filter((el) => el.getBoundingClientRect().right > edge.right + 0.5 || el.scrollWidth > el.clientWidth + 1)
            .map(
              (el) =>
                `${el.tagName}.${el.className}[sw=${el.scrollWidth},cw=${el.clientWidth},r=${Math.round(el.getBoundingClientRect().right)},pos=${getComputedStyle(el).position}]`,
            )
            .slice(0, 40)
          return {
            wide,
            rows: rowsFound,
            edge: { left: edge.left, right: edge.right },
            listScroll: [list.scrollWidth, list.clientWidth],
            pageScroll: [document.documentElement.scrollWidth, document.documentElement.clientWidth],
          }
        })
        assert.equal(found.rows.length, rows.length)
        assert.ok(
          found.listScroll[0] <= found.listScroll[1],
          `the list scrolls sideways (${found.listScroll}): ${found.wide.join(', ')}`,
        )
        assert.ok(found.pageScroll[0] <= found.pageScroll[1], `the page scrolls sideways (${found.pageScroll})`)
        for (const r of found.rows) {
          assert.ok(r.height >= TOUCH_TARGET - 0.5, `a row is ${r.height}px high`)
          assert.ok(
            r.left >= found.edge.left - 0.5 && r.right <= found.edge.right + 0.5,
            'a row reaches outside the list',
          )
          assert.deepEqual(r.outside, [], 'something in a row reaches outside it')
        }
        await page.getByText('Needs you (3)').waitFor()
        assert.ok(await page.getByText('Needs you (3)').isVisible())
      },
    )
  }
}
