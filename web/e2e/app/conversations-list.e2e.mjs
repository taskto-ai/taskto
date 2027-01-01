import assert from 'node:assert/strict'
import { api, scenario, setUp, TOUCH_TARGET } from '../support.mjs'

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
  await page.waitForURL('**/w/1/conversations/1')
  await page.getByLabel('Message', { exact: true }).waitFor()
  const starter = page.locator('.ui-chat-column > .ui-empty')
  await starter.waitFor()
  const box = await starter.boundingBox()
  const input = await page.locator('.ui-chat-composer-column').boundingBox()
  assert.ok(Math.abs(input.x - box.x) < 1)
  assert.ok(Math.abs(input.y - box.y - box.height) <= 12)
  for (let again = 0; again < 2; again++) {
    await Promise.all([
      page.waitForResponse(
        (response) =>
          response.request().method() === 'GET' && response.url().endsWith('/api/workspaces/1/conversations/1'),
      ),
      page.getByRole('button', { name: 'New', exact: true }).click(),
    ])
  }
  await page.getByLabel('Message', { exact: true }).fill('Hello')
  await Promise.all([
    page.waitForResponse((response) => response.url().endsWith('/messages') && response.status() === 202),
    page.getByLabel('Message', { exact: true }).press('Enter'),
  ])
  assert.equal(await page.locator('.ui-chat-rows .ui-row').count(), 1)
  assert.equal(created, 1)
})

scenario('visible conversation panes share a list and keep separate transcripts and drafts', async (s) => {
  const { page, context } = s
  await page.setViewportSize({ width: 1600, height: 900 })
  await setUp(s)
  const base = '/w/1/conversations'
  const conversations = [row(7, 'First chat'), row(8, 'Second chat'), row(9, 'Third chat')]
  let initialPaneListReads = 0
  await page.route('**/api/workspaces/1/conversations', (route) => {
    const { referer } = route.request().headers()
    if (referer && new URL(referer).pathname === `${base}/7`) initialPaneListReads++
    return route.fulfill({ json: { conversations } })
  })
  for (const chat of conversations) {
    const path = `**/api/workspaces/1/conversations/${chat.id}`
    await page.route(path, (route) => {
      if (route.request().method() === 'PATCH') {
        Object.assign(chat, route.request().postDataJSON(), { updated_at: '2026-12-02T10:00:00.000Z' })
      }
      return route.fulfill({ json: chat })
    })
    await page.route(`${path}/events`, (route) =>
      route.fulfill({
        contentType: 'text/event-stream',
        body: `data: ${JSON.stringify({
          type: 'value',
          value: { entries: [{ id: 1, kind: 'pi.user', model: [{ role: 'user', content: `Message ${chat.id}` }] }] },
        })}\n\n`,
      }),
    )
  }
  const deskPath = '/api/workspaces/1/desks/main'
  const { version } = await api(context, 'GET', deskPath)
  await api(context, 'PUT', `${deskPath}/layout`, {
    version,
    layout: {
      v: 1,
      focus: 'ga',
      root: {
        split: 'row',
        sizes: [0.5, 0.5],
        children: [
          {
            group: 'ga',
            active: 'ta',
            tabs: [
              { id: 'ta', path: `${base}/7` },
              { id: 'tb', path: '/w/1/home' },
            ],
          },
          {
            group: 'gb',
            active: 'tc',
            tabs: [
              { id: 'tc', path: `${base}/8` },
              { id: 'td', path: base },
            ],
          },
        ],
      },
    },
  })
  await page.goto(`${base}/7`)
  const first = page.locator('[data-pane="ga"]')
  const second = page.locator('[data-pane="gb"]')
  const lists = page.locator('.ui-chat-list')
  const firstList = first.locator('.ui-chat-list')
  const secondList = second.locator('.ui-chat-list')
  await first.getByText('Message 7', { exact: true }).waitFor()
  await second.getByText('Message 8', { exact: true }).waitFor()
  await firstList.getByRole('link', { name: 'Third chat' }).waitFor()
  assert.deepEqual(
    {
      lists: await lists.count(),
      appLinks: await lists.getByRole('link', { name: 'Build an app', exact: true }).count(),
    },
    { lists: 1, appLinks: 0 },
  )
  assert.equal(initialPaneListReads, 1)

  const firstDraft = first.getByRole('combobox', { name: 'Message', exact: true })
  const secondDraft = second.getByRole('combobox', { name: 'Message', exact: true })
  await firstDraft.fill('First draft')
  await secondDraft.fill('Second draft')
  await page.waitForURL(`**${base}/8`)
  assert.equal(await firstDraft.inputValue(), 'First draft')
  assert.equal(await secondDraft.inputValue(), 'Second draft')
  assert.equal(await firstList.count(), 1)
  assert.equal(await secondList.count(), 0)
  const panel = await second.getByRole('tabpanel').boundingBox()
  const transcript = await second.getByRole('region', { name: 'Conversation', exact: true }).boundingBox()
  assert.ok(transcript.width >= panel.width - 1, 'the second transcript uses the whole pane')

  await second.getByRole('button', { name: 'Second chat', exact: true }).click()
  await second.getByRole('textbox', { name: 'Title', exact: true }).fill('Renamed chat')
  await second.getByRole('button', { name: 'Save', exact: true }).click()
  await firstList.getByRole('link', { name: 'Renamed chat' }).waitFor()
  await firstList
    .locator('.ui-row', { hasText: 'Renamed chat' })
    .locator('[data-state="none"]')
    .waitFor({ state: 'attached' })

  await second.getByRole('tab', { name: 'Conversations', exact: true }).click()
  await secondList.getByRole('link', { name: 'Third chat' }).waitFor()
  assert.equal(await lists.count(), 1)
  await secondList.getByRole('link', { name: 'Third chat' }).click()
  await second.getByText('Message 9', { exact: true }).waitFor()
  assert.equal(await firstDraft.inputValue(), 'First draft')
  await firstList.getByRole('link', { name: 'Third chat' }).waitFor()
  assert.equal(await lists.count(), 1)

  await first.getByRole('tab', { name: 'Home', exact: true }).click()
  await secondList.getByRole('link', { name: 'Third chat' }).waitFor()
  assert.equal(await lists.count(), 1)
  await secondList.getByRole('link', { name: 'Renamed chat' }).click()
  await second.getByText('Message 8', { exact: true }).waitFor()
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

scenario('conversation filters offer one status and preserve a selected shared thread', async (s) => {
  const { page } = s
  await page.setViewportSize({ width: 1916, height: 925 })
  await setUp(s)
  const base = '/w/1/conversations'
  const mine = row(1, 'Plain')
  const theirs = row(4, 'Shared one', { role: 'viewer', owner: { id: 2, name: 'Test member' } })
  let sharedRows = []
  await page.route(/\/api\/workspaces\/1\/conversations(?:\?.*)?$/, (route) => {
    const query = new URL(route.request().url()).searchParams
    const conversations = query.has('archived') ? [] : query.has('shared') ? sharedRows : [mine, rows[1]]
    return route.fulfill({ json: { conversations } })
  })
  await page.route('**/api/workspaces/1/conversations/4', (route) => route.fulfill({ json: theirs }))
  await page.route('**/api/workspaces/1/conversations/4/events', (route) =>
    route.fulfill({ contentType: 'text/event-stream', body: 'data: {"type":"value","value":{"entries":[]}}\n\n' }),
  )
  await page.goto(base)
  const list = page.getByRole('region', { name: 'Conversations' })
  const pick = page.getByText('Select a conversation from the list.', { exact: true })
  const nothingShared = page.getByText('Nobody has shared a conversation with you.', { exact: true })
  await page.getByRole('heading', { name: 'Ask the agent' }).waitFor()
  assert.equal(await pick.isVisible(), false)
  const heading = await list.getByRole('heading', { name: 'Conversations', exact: true }).boundingBox()
  const mineChoice = list.getByRole('radio', { name: 'Mine' })
  await mineChoice.focus()
  await page.keyboard.press('ArrowRight')
  await nothingShared.waitFor()
  assert.equal(await nothingShared.count(), 1)
  assert.equal(await pick.isVisible(), false)
  assert.deepEqual(await list.getByRole('heading', { name: 'Conversations', exact: true }).boundingBox(), heading)

  const sharedArchive = list.getByRole('button', { name: 'Shared archive' })
  await sharedArchive.focus()
  await page.keyboard.press('Space')
  await page.getByText('No archived conversations shared with you.').waitFor()
  assert.equal(await sharedArchive.getAttribute('aria-pressed'), 'true')
  assert.equal(await sharedArchive.evaluate((el) => el === document.activeElement), true)
  sharedRows = [theirs]
  await page.keyboard.press('Space')
  await pick.waitFor()
  await list.getByRole('link', { name: 'Shared one' }).click()
  await page.getByRole('heading', { name: 'Shared one' }).waitFor()
  await page.getByText('Shared by Test member, read only').waitFor()
  assert.equal(await page.getByLabel('Message', { exact: true }).count(), 0)
  assert.equal(await pick.isVisible(), false)
  await sharedArchive.click()
  await page.getByText('No archived conversations shared with you.').waitFor()
  assert.equal(await page.getByRole('heading', { name: 'Shared one' }).isVisible(), true)

  await page.setViewportSize({ width: 390, height: 844 })
  await page.getByRole('link', { name: 'All conversations' }).click()
  await page.getByText('No archived conversations shared with you.').waitFor()
  assert.equal(await page.getByText('No archived conversations shared with you.').count(), 1)
  assert.equal(await page.getByRole('radio', { name: 'Shared with me' }).isChecked(), true)
})

scenario(
  'citing a file of Files & Docs in a conversation opens the owner’s draft without sending a message',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((candidate) => candidate.kind === 'private')
    await api(context, 'PUT', `/api/workspaces/1/spaces/${space.id}/docs/brief.md`, { content: '# Launch brief' })
    const chat = row(7, 'Release planning')
    const base = '**/api/workspaces/1/conversations'
    const writes = []
    page.on('request', (request) => {
      if (request.method() !== 'POST') return
      const path = new URL(request.url()).pathname
      if (path.includes('/conversations') && path !== `/api/workspaces/1/conversations/${chat.id}/foreground`) {
        writes.push(path)
      }
    })
    await page.route(base, (route) => route.fulfill({ json: { conversations: [chat, rows[3]] } }))
    await page.route(`${base}/7`, (route) => route.fulfill({ json: chat }))
    await page.route(`${base}/7/model`, (route) => route.fulfill({ json: chat.model }))
    await page.route(`${base}/7/members`, (route) => route.fulfill({ json: { members: [] } }))
    await page.route(`${base}/7/events`, (route) =>
      route.fulfill({ contentType: 'text/event-stream', body: 'data: {"type":"value","value":{"entries":[]}}\n\n' }),
    )
    await page.goto('/w/1/knowledge')
    await page.getByRole('button', { name: 'Actions for brief.md' }).click()
    await page.getByRole('menuitem', { name: 'Cite in a conversation' }).click()
    const chooser = page.getByRole('dialog', { name: 'Cite in a conversation' })
    const choice = chooser.getByRole('button', { name: chat.title })
    await choice.waitFor()
    assert.equal(await chooser.getByText('Shared one').count(), 0)
    await choice.click()
    await page.waitForURL('**/w/1/conversations/7')
    const message = page.getByLabel('Message', { exact: true })
    await page.waitForFunction(() =>
      document.querySelector('.ui-chat-composer-column textarea')?.value.includes('brief.md'),
    )
    assert.equal((await message.inputValue()).trim(), 'brief.md')
    assert.equal(await page.locator('.ui-chat-composer-column .ui-chat-link-chip').count(), 1)
    const draft = await page.evaluate(() => localStorage.getItem('taskto:message:1:/api/workspaces/1/conversations/7'))
    assert.equal(draft?.trim(), `[brief.md](/w/1/knowledge/${space.id}%3Abrief.md)`)
    assert.deepEqual(writes, [])
  },
)
