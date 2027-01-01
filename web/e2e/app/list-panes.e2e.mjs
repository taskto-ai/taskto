import assert from 'node:assert/strict'
import { api, scenario, setUp, smallTargets } from '../support.mjs'

const chat = {
  id: 1,
  workspace_id: 1,
  title: 'Plan the launch week',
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
  model: null,
}

async function seed(s, locale) {
  const { page, context } = s
  await setUp(s)
  await api(context, 'PATCH', '/api/me', { locale })
  await page.route(/\/api\/workspaces\/1\/conversations$/, (route) =>
    route.fulfill({ json: { conversations: [chat, { ...chat, id: 2, title: 'Another chat' }] } }),
  )
  await page.route(/\/api\/workspaces\/1\/conversations\/1$/, (route) => route.fulfill({ json: chat }))
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const { id: space } = spaces.find((x) => x.kind === 'private')
  await api(context, 'PUT', `/api/workspaces/1/spaces/${space}/docs/plan.md`, { content: '# Plan\n', message: 'Add' })
  const routine = await api(context, 'POST', '/api/workspaces/1/routines', {
    title: 'Morning summary',
    prompt: 'Summarize my boards',
    calendar: { days: ['mon'], at: '08:00', time_zone: 'Europe/Lisbon' },
    model: { provider: '', model_id: '' },
    notify: 'agent',
  })
  return [
    { path: '/w/1/conversations/1', current: '.ui-chat-rows .ui-row[data-current]', text: '.ui-row-title' },
    { path: `/w/1/knowledge/${space}:plan.md`, current: '.kb-tree .ui-pane-row:has([aria-current])' },
    {
      path: `/w/1/conversations/routines:${routine.id}`,
      current: '.ui-routines-list .ui-row[data-current]',
      text: '.ui-row-title',
    },
  ]
}

for (const locale of ['en', 'pt-BR']) {
  scenario(
    `the chats, files and routines lists share one header, edge and selected row, ${locale}`,
    async (s) => {
      const { page } = s
      const panes = await seed(s, locale)
      const found = []
      for (const { path, current, text } of panes) {
        await page.goto(path)
        const row = page.locator(current)
        await row.waitFor()
        await page.mouse.move(1439, 1)
        await page.evaluate(() => document.fonts.ready)
        found.push(
          await row.evaluate((el, inner) => {
            const title = document.querySelector('.ui-pane-title')
            const bar = document.querySelector('.ui-pane-bar')
            const actions = document.querySelector('.ui-pane-actions')
            const style = getComputedStyle(el)
            const at = (x) => x.getBoundingClientRect()
            return {
              title: [at(title).left, at(title).height, getComputedStyle(title).font],
              bar: [at(bar).top, at(bar).height],
              end: at(actions).right,
              row: [at(el).left, at(el).right, style.borderRadius, style.backgroundColor, style.borderBlockEndWidth],
              text: inner ? at(el.querySelector(inner)).left : at(title).left,
            }
          }, text),
        )
      }
      assert.deepEqual(found[1], found[0])
      assert.deepEqual(found[2], found[0])
      assert.equal(found[0].text, found[0].title[0], 'the rows’ text starts where the title does')
      assert.equal(found[0].title[1], 24, 'the title is on one line')
    },
    { viewport: { width: 1440, height: 900 } },
  )
}

scenario(
  'on a phone the chats and files lists keep every control of the header a touch target',
  async (s) => {
    const { page } = s
    await seed(s, 'en')
    for (const width of [320, 390]) {
      await page.setViewportSize({ width, height: 844 })
      for (const path of ['/w/1/conversations', '/w/1/knowledge']) {
        await page.goto(path)
        await page.locator('.ui-pane-head').waitFor()
        await page.locator('.ui-pane-row').first().waitFor()
        assert.deepEqual(
          await smallTargets(page, '.ui-pane-head :is(button, a, input), .ui-pane-row :is(button, a)'),
          [],
        )
        const [scroll, client] = await page.evaluate(() => [
          document.documentElement.scrollWidth,
          document.documentElement.clientWidth,
        ])
        assert.ok(scroll <= client, `${path} scrolls sideways at ${width}px`)
      }
    }
  },
  { viewport: { width: 390, height: 844 }, touch: true },
)

for (const locale of ['en', 'pt-BR']) {
  scenario(
    `on a phone the actions of the chats and files lists stay beside the title, ${locale}`,
    async (s) => {
      const { page } = s
      await seed(s, locale)
      for (const path of ['/w/1/conversations', '/w/1/knowledge']) {
        await page.goto(path)
        await page.locator('.ui-pane-row').first().waitFor()
        await page.evaluate(() => document.fonts.ready)
        for (const dir of ['ltr', 'rtl']) {
          for (const width of [320, 390, 430]) {
            await page.setViewportSize({ width, height: 844 })
            const m = await page.evaluate((to) => {
              document.documentElement.dir = to
              const title = document.querySelector('.ui-pane-title')
              const actions = document.querySelector('.ui-pane-actions').getBoundingClientRect()
              const text = title.firstChild
              const broken = [...text.data.matchAll(/\S+/g)].filter((word) => {
                const range = document.createRange()
                range.setStart(text, word.index)
                range.setEnd(text, word.index + word[0].length)
                return range.getClientRects().length > 1
              })
              const { top, bottom, left, right } = title.getBoundingClientRect()
              return {
                beside:
                  actions.top < bottom && actions.bottom > top && (actions.left >= right || actions.right <= left),
                broken: broken.map(([word]) => word),
                clipped: title.scrollWidth > title.clientWidth,
              }
            }, dir)
            assert.deepEqual(m, { beside: true, broken: [], clipped: false }, `${path} at ${width}px, ${dir}`)
          }
        }
      }
    },
    { viewport: { width: 390, height: 844 }, touch: true },
  )
}
