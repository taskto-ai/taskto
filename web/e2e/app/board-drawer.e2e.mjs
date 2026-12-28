import assert from 'node:assert/strict'
import { api, scenario, setUp } from '../support.mjs'

const COLUMNS = ['backlog', 'todo', 'doing', 'review', 'done']

scenario(
  'a card opened after a reload fits the window once it has slid in',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((x) => x.kind === 'private')
    const base = `/api/workspaces/1/spaces/${space.id}/boards`
    const { boards } = await api(context, 'GET', base)
    await api(context, 'POST', `${base}/${boards[0].id}/cards`, { title: 'After a reload', column: 'todo' })
    await page.goto('/w/1/boards')
    await page.getByRole('button', { name: /^After a reload/ }).waitFor()
    await page.reload()
    await page.getByRole('button', { name: /^After a reload/ }).click()
    const drawer = page.getByRole('region', { name: 'After a reload' })
    await drawer.waitFor()
    await drawer.evaluate((el) =>
      Promise.all(el.getAnimations({ subtree: true }).map((a) => a.finished.catch(() => {}))),
    )
    const width = page.viewportSize().width
    for (const name of ['Close', 'Comment']) {
      const box = await drawer.getByRole('button', { name, exact: true }).boundingBox()
      assert.ok(
        box.x >= 0 && box.x + box.width <= width,
        `${name} (${box.x}..${box.x + box.width}) is inside ${width}px`,
      )
    }
    const edge = await drawer.boundingBox()
    assert.ok(edge.x + edge.width <= width, `the drawer ends at ${edge.x + edge.width} of ${width}px`)
  },
  { viewport: { width: 1440, height: 900 } },
)

scenario(
  'a card shows its whole menu arrows, and a property added and cancelled keeps the focus in place',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const base = `/api/workspaces/1/spaces/${spaces.find((x) => x.kind === 'private').id}/boards`
    const { boards } = await api(context, 'GET', base)
    await api(context, 'POST', `${base}/${boards[0].id}/cards`, { title: 'Bare card', column: 'todo' })
    await api(context, 'POST', '/api/workspaces/1/spaces', { name: 'A second space' })
    await page.goto('/w/1/boards')
    await page.getByRole('button', { name: /^Bare card/ }).click()
    const drawer = page.getByRole('region', { name: 'Bare card' })
    await drawer.getByRole('button', { name: 'Link a conversation' }).waitFor()
    const cut = await page
      .locator('.ui-board-value-button .ui-button-label')
      .evaluateAll((els) => els.map((el) => el.scrollWidth - el.clientWidth))
    assert.deepEqual(cut, [0, 0, 0], 'the space, status and assignee buttons show their arrow whole')

    const facts = await drawer.locator('.ui-board-facts > .ui-board-prop').evaluateAll((els) =>
      els.map((el) => {
        const { x, y } = el.getBoundingClientRect()
        return { x, y }
      }),
    )
    assert.equal(facts[0].y, facts[1].y, 'status and assignee share a line')
    assert.ok(facts[1].x > facts[0].x && facts[2].y > facts[0].y)

    const lines = await drawer
      .locator('.ui-board-add-parts .ui-button')
      .evaluateAll((els) => new Set(els.map((el) => el.getBoundingClientRect().y)).size)
    assert.equal(lines, 1, 'what can be added fits on one line')

    for (const [name, row] of [
      ['Add a label', 'Labels'],
      ['Mark as blocked', 'Blocked'],
      ['Link a document', 'Documents'],
      ['Link a conversation', 'Conversations'],
    ]) {
      const add = drawer.getByRole('button', { name, exact: true })
      await add.focus()
      await page.keyboard.press('Enter')
      await drawer.locator('dt', { hasText: row }).waitFor()
      assert.equal(await page.evaluate(() => document.activeElement.tagName), 'INPUT')
      await page.keyboard.press('Escape')
      await drawer.locator('dt', { hasText: row }).waitFor({ state: 'detached' })
      await add.waitFor()
      assert.equal(await add.evaluate((el) => el === document.activeElement), true, `${name} has the focus back`)
    }
  },
)

scenario('a link that fails or conflicts under a long description says so where it can be seen', async (s) => {
  const { page, context } = s
  await setUp(s)
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const space = spaces.find((x) => x.kind === 'private')
  const base = `/api/workspaces/1/spaces/${space.id}/boards`
  const { boards } = await api(context, 'GET', base)
  const body = Array.from({ length: 60 }, (_, i) => `Paragraph ${i + 1}`).join('\n\n')
  const made = await api(context, 'POST', `${base}/${boards[0].id}/cards`, {
    title: 'Long card',
    column: 'todo',
    body,
  })
  await api(context, 'PUT', `/api/workspaces/1/spaces/${space.id}/docs/plan.md`, { content: '# Plan' })
  await page.goto('/w/1/boards')
  await page.getByRole('button', { name: /^Long card/ }).click()
  const drawer = page.getByRole('region', { name: 'Long card' })
  const answers = [
    { status: 500, json: { error: 'no', code: 'internal' } },
    {
      status: 409,
      json: { error: 'changed', code: 'card_changed', current: { ...made, version: made.version + 1 } },
    },
  ]
  await page.route(`**/cards/${made.id}`, (route) =>
    route.request().method() === 'PATCH' && answers.length > 0 ? route.fulfill(answers.shift()) : route.continue(),
  )
  await drawer.getByRole('button', { name: 'Link a document', exact: true }).click()
  const pick = drawer.getByRole('button', { name: /^Link .*plan/i })
  for (const said of [null, 'Load their version']) {
    await pick.click()
    const notice = drawer.getByRole('alert').first()
    await notice.waitFor()
    if (said) await drawer.getByRole('button', { name: said }).waitFor()
    const box = await notice.boundingBox()
    assert.ok(box.y >= 0 && box.y + box.height <= page.viewportSize().height, `the notice is at ${box.y}`)
  }
})

for (const width of [1100, 1440, 1920]) {
  scenario(
    `an open card lies over a ${width}px board, which keeps its width and its reach`,
    async (s) => {
      const { page, context } = s
      await setUp(s)
      await page.setViewportSize({ width, height: 900 })
      const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
      const space = spaces.find((x) => x.kind === 'private')
      const base = `/api/workspaces/1/spaces/${space.id}/boards`
      const { boards } = await api(context, 'GET', base)
      const cards = `${base}/${boards[0].id}/cards`
      for (const column of COLUMNS) await api(context, 'POST', cards, { title: `In ${column}`, column })
      await page.goto('/w/1/boards')
      const tile = (name) => page.getByRole('button', { name: new RegExp(`^${name}`) })
      await tile('In done').waitFor()

      const columns = page.locator('.ui-board-columns')
      const widths = async () =>
        columns
          .locator('.ui-board-column')
          .evaluateAll((els) => els.map((e) => Math.round(e.getBoundingClientRect().width)))
      const closed = await widths()

      await tile('In done').click()
      const drawer = page.getByRole('region', { name: 'In done' })
      await drawer.waitFor()
      await drawer.evaluate((el) =>
        Promise.all(el.getAnimations({ subtree: true }).map((a) => a.finished.catch(() => {}))),
      )
      const edge = (await drawer.boundingBox()).x
      assert.deepEqual(await widths(), closed, 'the columns keep the width they have with the card closed')

      const add = page.getByRole('button', { name: 'Add a card', exact: true })
      const addBox = await add.boundingBox()
      assert.ok(
        addBox.x + addBox.width <= edge,
        `Add a card (${addBox.x + addBox.width}) is clear of the drawer (${edge})`,
      )

      const open = await tile('In done').boundingBox()
      assert.ok(
        open.x + open.width <= edge + 1,
        `the open tile (${open.x + open.width}) is beside the drawer (${edge})`,
      )

      await columns.evaluate((el) => {
        el.scrollLeft = el.scrollWidth
      })
      const last = await columns.locator('.ui-board-column').last().boundingBox()
      assert.ok(last.x + last.width <= edge + 1, `the last column (${last.x + last.width}) clears the drawer (${edge})`)

      await columns.evaluate((el) => {
        el.scrollLeft = 0
      })
      for (const name of ['In review', 'In done']) {
        await tile(name).focus()
        const box = await tile(name).boundingBox()
        assert.ok(
          box.x + box.width <= edge + 1,
          `${name} with the focus (${box.x + box.width}) is beside the drawer (${edge})`,
        )
      }

      await columns.evaluate((el) => {
        el.scrollLeft = el.scrollWidth
      })
      await tile('In backlog').focus()
      const start = await columns.boundingBox()
      const first = await tile('In backlog').boundingBox()
      assert.ok(first.x >= start.x - 1, `In backlog with the focus (${first.x}) is whole after the start (${start.x})`)

      await drawer.getByRole('button', { name: 'Close', exact: true }).focus()
      await page.keyboard.press('Escape')
      await drawer.waitFor({ state: 'detached' })
      assert.equal(await tile('In done').evaluate((el) => el === document.activeElement), true)
      assert.deepEqual(await widths(), closed)

      await tile('In done').click()
      await drawer.waitFor()
      await drawer.getByLabel('Comment', { exact: true }).fill('Half a thought')
      await drawer.getByRole('button', { name: 'Close', exact: true }).click()
      const question = page.getByRole('alertdialog', { name: 'Discard what you haven’t saved?' })
      await question.waitFor()
      const q = await question.boundingBox()
      assert.ok(q.width >= 300 && q.width <= 600, `the question is ${q.width}px wide`)
      assert.ok(q.height <= 400, `the question is ${q.height}px tall`)
      for (const name of ['Cancel', 'Discard']) {
        const b = await question.getByRole('button', { name, exact: true }).boundingBox()
        assert.ok(
          b.x >= q.x && b.y >= q.y && b.x + b.width <= q.x + q.width + 1 && b.y + b.height <= q.y + q.height + 1,
          `${name} (${b.x},${b.y} ${b.width}x${b.height}) is inside the question (${q.x},${q.y} ${q.width}x${q.height})`,
        )
      }
      await question.getByRole('button', { name: 'Cancel', exact: true }).click({ timeout: 5_000 })
      await question.waitFor({ state: 'detached' })
      assert.equal(await drawer.getByLabel('Comment', { exact: true }).inputValue(), 'Half a thought')
      await drawer.getByRole('button', { name: 'Close', exact: true }).click()
      await question.getByRole('button', { name: 'Discard', exact: true }).click({ timeout: 5_000 })
      await drawer.waitFor({ state: 'detached' })

      await tile('In todo').click()
      await page.locator('.ui-board-drawer').waitFor()
      await columns.evaluate((el) => {
        el.scrollLeft = 0
      })
      const end = await columns.boundingBox()
      const from = await tile('In backlog').boundingBox()
      const cdp = await context.newCDPSession(page)
      const mouse = (type, x, y, buttons = 1) =>
        cdp.send('Input.dispatchMouseEvent', { type, x, y, button: 'left', buttons, clickCount: 1 })
      const [sx, sy] = [from.x + 40, from.y + from.height / 2]
      const ex = end.x + end.width - 6
      await mouse('mouseMoved', sx, sy, 0)
      await mouse('mousePressed', sx, sy)
      for (let i = 1; i <= 20; i++) await mouse('mouseMoved', sx + ((ex - sx) * i) / 20, sy)
      for (let i = 0; i < 30; i++) {
        await mouse('mouseMoved', ex + (i % 2), sy)
        await page.waitForTimeout(50)
      }
      const scrolled = await columns.evaluate((el) => el.scrollLeft)
      await mouse('mouseReleased', ex, sy, 0)
      assert.ok(scrolled > 0, `dragging to the edge beside the drawer scrolls the board (${scrolled})`)
    },
    { viewport: { width, height: 900 } },
  )
}
