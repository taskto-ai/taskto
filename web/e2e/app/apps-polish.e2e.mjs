import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { api, openRecords, scenario, setUp, smallTargets, splitFromMenu } from '../support.mjs'

const repo = join(dirname(fileURLToPath(import.meta.url)), '../../..')
const expenses = JSON.parse(readFileSync(join(repo, 'internal/apps/templates/expense-tracker.json'), 'utf8'))

const conversation = {
  id: 7,
  workspace_id: 1,
  title: 'Gym tracker',
  archived_at: null,
  created_at: '2026-12-06T10:00:00Z',
  updated_at: '2026-12-06T10:00:00Z',
  cli_permissions: 'ask',
  origin: null,
  role: 'owner',
  owner: { id: 1, name: 'Owner', agent: false },
}

async function privateSpace(context) {
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  return spaces.find((x) => x.kind === 'private')
}

async function publish(context, space, body) {
  const base = `/api/workspaces/1/spaces/${space.id}/apps`
  const app = await api(context, 'POST', base, body)
  await api(context, 'POST', `${base}/${app.id}/publish`, { version: app.version, acknowledge: [] })
  return app
}

async function assertControlsInsideCard(card, box) {
  await card.getByRole('button', { name: /^More actions for / }).waitFor()
  const controls = await card.getByRole('link').or(card.getByRole('button')).all()
  for (const control of controls) {
    const bounds = await control.boundingBox()
    const name = (await control.getAttribute('aria-label')) ?? (await control.textContent())
    assert.ok(
      bounds &&
        bounds.x >= box.x &&
        bounds.x + bounds.width <= box.x + box.width &&
        bounds.y >= box.y &&
        bounds.y + bounds.height <= box.y + box.height,
      `${name} stays inside its app card`,
    )
  }
}

scenario(
  'Apps cards stay compact on a wide desk and stack in a split pane and on a phone',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const space = await privateSpace(context)
    await api(context, 'POST', '/api/workspaces/1/spaces', { name: 'Studio' })

    const mine = page.getByRole('region', { name: 'Mine' })
    const studio = page.getByRole('region', { name: 'Studio' })
    const apps = mine.getByRole('list', { name: 'Mine' }).getByRole('listitem')
    await page.goto('/w/1/apps')
    const intro = page.locator('.apps-index .ui-empty')
    await intro.getByText('No apps yet', { exact: true }).waitFor()
    assert.equal(await intro.getByRole('link', { name: 'Build an app' }).getAttribute('href'), '/w/1/apps/build')
    assert.equal(
      await intro.getByRole('link', { name: 'Start from a template' }).getAttribute('href'),
      '/w/1/apps/templates',
    )
    assert.ok((await intro.boundingBox()).width < 640)
    await mine.waitFor()
    await studio.waitFor()

    const live = await publish(context, space, { name: 'Expenses', definition: expenses.definition })
    await page.reload()
    const liveCard = apps.filter({ has: page.getByRole('link', { name: 'Expenses', exact: true }) })
    await liveCard.waitFor()
    const single = await liveCard.boundingBox()
    assert.ok(single.width < 400)
    await api(context, 'POST', `/api/workspaces/1/spaces/${space.id}/apps`, {
      name: 'Equipment',
      definition: expenses.definition,
    })
    await page.reload()
    const draftCard = apps.filter({ has: page.getByRole('link', { name: 'Equipment', exact: true }) })
    await draftCard.waitFor()
    const wide = await Promise.all([liveCard.boundingBox(), draftCard.boundingBox()])
    assert.equal(wide[0].width, single.width)
    assert.equal(wide[0].y, wide[1].y)
    assert.ok(Math.abs(wide[1].x - wide[0].x) < 420)
    await assertControlsInsideCard(liveCard, wide[0])
    await assertControlsInsideCard(draftCard, wide[1])

    await page.setViewportSize({ width: 1280, height: 900 })
    assert.equal((await liveCard.boundingBox()).y, (await draftCard.boundingBox()).y)
    await splitFromMenu(page)
    await page.waitForFunction(() => document.querySelectorAll('.desk-pane').length === 2)
    const split = await Promise.all([liveCard.boundingBox(), draftCard.boundingBox()])
    assert.equal(split[0].x, split[1].x)
    assert.notEqual(split[0].y, split[1].y)
    const splitContent = await page.locator('.apps-index:visible > .ui-page-inner').evaluate((inner) => {
      const outer = inner.parentElement
      const style = getComputedStyle(outer)
      const paddingStart = parseFloat(style.paddingInlineStart)
      return {
        start: outer.getBoundingClientRect().left + paddingStart,
        available: outer.clientWidth - paddingStart - parseFloat(style.paddingInlineEnd),
        width: inner.getBoundingClientRect().width,
      }
    })
    assert.ok(Math.abs(splitContent.width - splitContent.available) < 1.5, 'the directory fits the split pane')
    assert.ok(Math.abs(split[0].x - splitContent.start) < 1.5, 'the cards align with the start of the split pane')
    assert.ok(split.every((box) => box.x + box.width <= splitContent.start + splitContent.width))
    await assertControlsInsideCard(liveCard, split[0])
    await assertControlsInsideCard(draftCard, split[1])
    await draftCard.getByRole('button', { name: 'More actions for Equipment' }).click()
    await draftCard.getByRole('menuitem', { name: 'Rename' }).click()
    const rename = page.getByRole('dialog', { name: 'Rename Equipment' })
    await rename.getByRole('button', { name: 'Cancel' }).click()

    await page.setViewportSize({ width: 320, height: 844 })
    await page.goto('/w/1/apps')
    await draftCard.waitFor()
    const phone = await Promise.all([liveCard.boundingBox(), draftCard.boundingBox()])
    assert.equal(phone[0].x, phone[1].x)
    assert.notEqual(phone[0].y, phone[1].y)
    assert.ok(phone.every((box) => box.x >= 0 && box.x + box.width <= 320))
    await assertControlsInsideCard(liveCard, phone[0])
    await assertControlsInsideCard(draftCard, phone[1])
    assert.deepEqual(await smallTargets(page, '.apps-index .ui-button, .apps-index .ui-icon-button'), [])
    await liveCard.getByRole('link', { name: 'Expenses', exact: true }).tap()
    await page.waitForURL(`**/w/1/apps/${space.id}-${live.id}`)
    await page.getByRole('button', { name: 'New expense' }).waitFor()
  },
  { viewport: { width: 2200, height: 900 }, touch: true },
)

for (const width of [390, 320]) {
  scenario(
    `at ${width}px on a touch screen the builder's bar, chat header and composer stay inside the screen with 44px controls`,
    async (s) => {
      const { page, context } = s
      await setUp(s)
      const space = await privateSpace(context)
      await page.route('**/api/workspaces/1/conversations/7', (route) =>
        route.request().method() === 'GET' ? route.fulfill({ json: conversation }) : route.continue(),
      )
      await page.setViewportSize({ width, height: 844 })
      await page.evaluate(
        ([id, spaceId]) => {
          localStorage.setItem('taskto:drafts-of', '1')
          localStorage.setItem(`taskto:builder:1:1:${id}`, JSON.stringify({ space: spaceId }))
        },
        [conversation.id, space.id],
      )
      await page.goto('/w/1/apps/build-7')
      await page.getByRole('button', { name: 'More actions' }).first().waitFor()
      await page.getByRole('radio', { name: 'Preview' }).waitFor({ state: 'attached' })
      const selector = '.apps-builder button, .apps-builder a, .apps-builder input, .apps-builder textarea'
      assert.deepEqual(await smallTargets(page, selector), [])
      const outside = await page.locator(selector).evaluateAll((els) =>
        els
          .map((el) => ({ el, r: el.getBoundingClientRect() }))
          .filter(({ r }) => r.width > 0 && (r.left < -0.5 || r.right > document.documentElement.clientWidth + 0.5))
          .map(
            ({ el, r }) => `${el.getAttribute('aria-label') || el.textContent.trim()} ends at ${Math.round(r.right)}`,
          ),
      )
      assert.deepEqual(outside, [])
      for (const name of ['More actions', 'Talk to the agent', 'Share']) {
        const box = await page.getByRole('button', { name }).first().boundingBox()
        assert.ok(box.width >= 44 - 0.5, `${name} is ${box.width}px wide`)
      }
      const send = await page.locator('.ui-chat-send').boundingBox()
      assert.ok(send.width >= 44 - 0.5, `Send is ${send.width}px wide`)
    },
    { touch: true },
  )
}

scenario(
  'at 320px in Portuguese with a larger text size the chat header’s buttons stay inside the screen and can be tapped',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const space = await privateSpace(context)
    await api(context, 'PATCH', '/api/me', { locale: 'pt-BR' })
    await page.route('**/api/workspaces/1/conversations/7', (route) =>
      route.request().method() === 'GET' ? route.fulfill({ json: conversation }) : route.continue(),
    )
    await page.setViewportSize({ width: 320, height: 844 })
    await page.evaluate(
      ([id, spaceId]) => {
        localStorage.setItem('taskto:drafts-of', '1')
        localStorage.setItem(`taskto:builder:1:1:${id}`, JSON.stringify({ space: spaceId }))
      },
      [conversation.id, space.id],
    )
    await page.goto('/w/1/apps/build-7')
    await page.locator('.ui-chat-actions button').first().waitFor()
    await page.addStyleTag({ content: 'html { font-size: 20px; }' })
    const outside = await page.locator('.ui-chat-head button, .ui-chat-head a').evaluateAll((els) =>
      els
        .map((el) => ({ el, r: el.getBoundingClientRect() }))
        .filter(({ r }) => r.width > 0 && (r.left < -0.5 || r.right > document.documentElement.clientWidth + 0.5))
        .map(({ el, r }) => `${el.getAttribute('aria-label') || el.textContent.trim()} ends at ${Math.round(r.right)}`),
    )
    assert.deepEqual(outside, [])
  },
  { touch: true },
)

async function resizeAndSettle(page, header, width) {
  await page.setViewportSize({ width, height: 844 })
  const wide = await page.evaluate(() => matchMedia('(width > 56.25rem)').matches)
  await page.locator(wide ? '.desk-root' : '.desk-narrow').waitFor()
  await header.getByRole('button', { name: 'More actions' }).waitFor()
}

scenario(
  'a published app’s header groups its ways to open it elsewhere on a phone, and the page logs no warnings',
  async (s) => {
    const { page, context } = s
    const logged = []
    page.on('console', (m) => ['warning', 'error'].includes(m.type()) && logged.push(`${m.type()}: ${m.text()}`))
    await setUp(s)
    const space = await privateSpace(context)
    const app = await publish(context, space, { name: 'Expenses', definition: expenses.definition })
    const address = `/w/1/apps/${space.id}-${app.id}`

    await page.goto(address)
    await page.getByRole('button', { name: 'New expense' }).waitFor()
    const header = page
      .locator('.ui-page-header')
      .filter({ has: page.getByRole('heading', { level: 1, name: 'Expenses' }) })
    await header.getByRole('button', { name: 'More actions' }).waitFor()
    for (const width of [1440, 820, 390]) {
      await resizeAndSettle(page, header, width)
      assert.equal(await header.getByRole('button', { name: 'Open in a new window' }).count(), 0)
      assert.equal(await header.getByRole('link', { name: 'Open in a new tab' }).count(), 0)
      const rows = await header.locator('.ui-page-header-actions > *').evaluateAll((els) => {
        const tops = new Set(
          els.map((el) => Math.round(el.getBoundingClientRect().top)).filter((_, i) => els[i].offsetHeight > 0),
        )
        return tops.size
      })
      assert.equal(rows, 1, `the header's actions take ${rows} rows at ${width}px`)
    }
    const longName = 'Quarterly travel and subscription expenses for the whole regional sales organisation'
    const long = await publish(context, space, { name: longName, definition: expenses.definition })
    await page.setViewportSize({ width: 1440, height: 900 })
    await page.goto(`/w/1/apps/${space.id}-${long.id}`)
    const longHeader = page
      .locator('.ui-page-header')
      .filter({ has: page.getByRole('heading', { level: 1, name: longName }) })
    await longHeader.getByRole('button', { name: 'More actions' }).waitFor()
    const place = await longHeader.evaluate((el) => {
      const title = el.querySelector('.ui-page-header-title').getBoundingClientRect()
      const actions = el.querySelector('.ui-page-header-actions').getBoundingClientRect()
      return { titleTop: title.top, titleBottom: title.bottom, actionsTop: actions.top, actionsBottom: actions.bottom }
    })
    assert.ok(place.actionsTop < place.titleBottom, 'the actions stand beside a long name, not under it')
    assert.ok(place.actionsBottom - place.actionsTop < 60, 'the actions are one row')
    await page.goto(address)
    await resizeAndSettle(page, header, 390)
    await header.getByRole('button', { name: 'More actions' }).click()
    assert.deepEqual(await page.getByRole('menuitem').allTextContents(), ['Open in a new window', 'Open in a new tab'])
    assert.deepEqual(await page.getByRole('menuitemcheckbox').allTextContents(), ['Records and changes'])
    const [popup] = await Promise.all([
      page.context().waitForEvent('page'),
      page.getByRole('menuitem', { name: 'Open in a new tab' }).click(),
    ])
    assert.equal(new URL(popup.url()).pathname, `/w/1/run/${space.id}-${app.id}`)
    await popup.close()

    await page.goto('/w/1/apps/templates')
    await page.getByRole('button', { name: 'Use this template: Expense tracker' }).waitFor()
    await page.waitForTimeout(500)
    assert.deepEqual(
      logged.filter((line) => line.includes('MarkdownDirective')),
      [],
    )
  },
)

scenario(
  'the new reminder form keeps Back and Add side by side on a phone',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const space = await privateSpace(context)
    const base = `/api/workspaces/1/spaces/${space.id}`
    const app = await api(context, 'POST', `${base}/app-templates/reminders/install`, {})
    await api(context, 'POST', `${base}/apps/${app.id}/publish`, { version: app.version, acknowledge: [] })
    await page.goto(`/w/1/apps/${space.id}-${app.id}`)
    await page.getByRole('button', { name: 'New reminder' }).click()
    const back = await page.getByRole('button', { name: 'Back', exact: true }).boundingBox()
    const add = await page.getByRole('button', { name: 'Add', exact: true }).boundingBox()
    assert.ok(Math.abs(back.y - add.y) < 2, `Back is at ${back.y} and Add at ${add.y}: they stack`)
    assert.ok(add.x > back.x, 'Add follows Back on the same row')
  },
  { viewport: { width: 390, height: 844 }, touch: true },
)

scenario(
  'a draft reopened from the Apps list by its name offers Publish, and publishing it makes it live',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const space = await privateSpace(context)
    const base = `/api/workspaces/1/spaces/${space.id}/apps`
    await api(context, 'POST', base, { name: 'Expenses', definition: expenses.definition })
    await page.goto('/w/1/apps')
    await page.getByRole('link', { name: 'Expenses', exact: true }).click()
    await page.getByRole('heading', { name: 'Publish', level: 2 }).waitFor()
    await page.getByRole('button', { name: 'Publish', exact: true }).click()
    await page.getByText('Published as version 1.').waitFor()
    const { apps } = await api(context, 'GET', base)
    assert.equal(apps[0].live.number, 1)
  },
)

scenario(
  "a record's summary in Records and changes stays clear of its open chevron on a phone",
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const space = await privateSpace(context)
    const base = `/api/workspaces/1/spaces/${space.id}`
    const app = await api(context, 'POST', `${base}/app-templates/expense-tracker/install`, {})
    await api(context, 'POST', `${base}/apps/${app.id}/publish`, { version: app.version, acknowledge: [] })
    await page.goto(`/w/1/apps/${space.id}-${app.id}`)
    await page.getByRole('button', { name: 'New expense' }).click()
    await page.getByRole('textbox', { name: 'What was it for?' }).fill('Train to the client with the whole team')
    await page.getByRole('spinbutton', { name: 'Amount' }).fill('42.5')
    await page.getByLabel('Date', { exact: true }).fill('2026-12-05')
    await page.getByRole('button', { name: 'Transport', exact: true }).click()
    await page.getByRole('button', { name: 'Save expense' }).click()
    await page.getByText('Saved.').first().waitFor()

    await openRecords(page)
    const open = page.getByRole('button', { name: /^Open record/ }).first()
    await open.waitFor()
    const chevron = await open.boundingBox()
    const row = page.locator('.ui-explorer .ui-row').first()
    const lines = await row.locator('.ui-row-detail').evaluate((detail) => {
      const range = document.createRange()
      const rights = []
      for (const text of detail.querySelectorAll('*')) {
        if (text.children.length > 0) continue
        range.selectNodeContents(text)
        for (const r of range.getClientRects()) rights.push({ top: r.top, bottom: r.bottom, right: r.right })
      }
      return rights
    })
    assert.ok(lines.length > 0, 'the summary has text')
    for (const line of lines) {
      const beside = line.bottom > chevron.y && line.top < chevron.y + chevron.height
      assert.ok(
        !beside || line.right <= chevron.x,
        `a line of the summary reaches ${line.right}px, under the chevron that starts at ${chevron.x}px`,
      )
      assert.ok(line.right <= page.viewportSize().width, `a line of the summary leaves the screen at ${line.right}px`)
    }
  },
  { viewport: { width: 390, height: 844 }, touch: true },
)
