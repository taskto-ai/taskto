import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { api, holdReply, openRecords, scenario, setUp, smallTargets, splitFromMenu } from '../support.mjs'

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

async function assertControlsInsideRow(row, box) {
  await row.getByRole('button', { name: /^More actions for / }).waitFor()
  const controls = await row.getByRole('link').or(row.getByRole('button')).all()
  for (const control of controls) {
    const bounds = await control.boundingBox()
    const name = (await control.getAttribute('aria-label')) ?? (await control.textContent())
    assert.ok(
      bounds &&
        bounds.x >= box.x &&
        bounds.x + bounds.width <= box.x + box.width &&
        bounds.y >= box.y &&
        bounds.y + bounds.height <= box.y + box.height,
      `${name} stays inside its app row`,
    )
  }
}

scenario(
  'Apps keeps a short list centered and its actions reachable across panes',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const space = await privateSpace(context)
    await api(context, 'POST', '/api/workspaces/1/spaces', { name: 'Studio' })

    const mine = page.getByRole('region', { name: 'Personal' })
    const studio = page.getByRole('region', { name: 'Studio' })
    const apps = mine.getByRole('list', { name: 'Personal' }).getByRole('listitem')
    await page.goto('/w/1/apps')
    const intro = page.locator('.apps-index .ui-empty')
    await intro.getByText('No apps yet', { exact: true }).waitFor()
    assert.equal(await page.getByRole('link', { name: 'Build an app' }).getAttribute('href'), '/w/1/apps/build')
    assert.equal(await page.getByRole('link', { name: 'Templates' }).getAttribute('href'), '/w/1/apps/templates')
    assert.ok((await intro.boundingBox()).width < 640)
    await mine.waitFor()
    await studio.waitFor()

    const live = await publish(context, space, { name: 'Expenses', definition: expenses.definition })
    await page.reload()
    const liveRow = apps.filter({ has: page.getByRole('link', { name: 'Expenses', exact: true }) })
    await liveRow.waitFor()
    const single = await liveRow.boundingBox()
    const pane = await page.locator('.apps-index').boundingBox()
    assert.ok(single.width > 640 && single.width < 1050)
    assert.ok(Math.abs(single.x + single.width / 2 - (pane.x + pane.width / 2)) < 2, 'the row is centered')
    const draft = await api(context, 'POST', `/api/workspaces/1/spaces/${space.id}/apps`, {
      name: 'Equipment',
      definition: expenses.definition,
    })
    await page.reload()
    const draftRow = apps.filter({ has: page.getByRole('link', { name: 'Equipment', exact: true }) })
    await draftRow.waitFor()
    const wide = await Promise.all([liveRow.boundingBox(), draftRow.boundingBox()])
    assert.equal(wide[0].width, single.width)
    assert.equal(wide[0].x, wide[1].x)
    assert.notEqual(wide[0].y, wide[1].y)
    const edit = draftRow.getByRole('link', { name: 'Edit draft' })
    assert.equal(await edit.getAttribute('href'), `/w/1/apps/edit-${space.id}-${draft.id}`)
    await edit.focus()
    await page.keyboard.press('Tab')
    assert.ok(await draftRow.getByRole('button').evaluate((el) => el === document.activeElement))
    await assertControlsInsideRow(liveRow, wide[0])
    await assertControlsInsideRow(draftRow, wide[1])

    await page.setViewportSize({ width: 1280, height: 900 })
    assert.equal((await liveRow.boundingBox()).x, (await draftRow.boundingBox()).x)
    await splitFromMenu(page)
    await page.waitForFunction(() => document.querySelectorAll('.desk-pane').length === 2)
    const split = await Promise.all([liveRow.boundingBox(), draftRow.boundingBox()])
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
        end: inner.getBoundingClientRect().right,
      }
    })
    assert.ok(Math.abs(splitContent.width - splitContent.available) < 1.5, 'the directory fits the split pane')
    assert.ok(Math.abs(split[0].x - splitContent.start) < 1.5, 'the rows align with the start of the split pane')
    assert.ok(split.every((box) => box.x + box.width <= splitContent.end))
    await assertControlsInsideRow(liveRow, split[0])
    await assertControlsInsideRow(draftRow, split[1])
    await draftRow.getByRole('button', { name: 'More actions for Equipment' }).click()
    await draftRow.getByRole('menuitem', { name: 'Rename' }).click()
    const rename = page.getByRole('dialog', { name: 'Rename Equipment' })
    await rename.getByRole('button', { name: 'Cancel' }).click()

    await page.setViewportSize({ width: 320, height: 844 })
    await page.goto('/w/1/apps')
    await draftRow.waitFor()
    const phone = await Promise.all([liveRow.boundingBox(), draftRow.boundingBox()])
    assert.equal(phone[0].x, phone[1].x)
    assert.notEqual(phone[0].y, phone[1].y)
    assert.ok(phone.every((box) => box.x >= 0 && box.x + box.width <= 320))
    await assertControlsInsideRow(liveRow, phone[0])
    await assertControlsInsideRow(draftRow, phone[1])
    assert.deepEqual(await smallTargets(page, '.apps-index .ui-button, .apps-index .ui-icon-button'), [])
    await liveRow.getByRole('link', { name: 'Open app' }).tap()
    await page.waitForURL(`**/w/1/apps/${space.id}-${live.id}`)
    await page.getByRole('button', { name: 'New expense' }).waitFor()
  },
  { viewport: { width: 2200, height: 900 }, touch: true },
)

scenario(
  'a busy Apps list uses wide panes and wraps long names and draft actions at larger text sizes',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const space = await privateSpace(context)
    const base = `/api/workspaces/1/spaces/${space.id}/apps`
    const name = 'Quarterly'.repeat(10)
    const app = await publish(context, space, { name, definition: expenses.definition })
    const { version } = await api(context, 'GET', `${base}/${app.id}`)
    const definition = structuredClone(expenses.definition)
    definition.screens[0].components.find((c) => c.id === 'list-new-label').text = 'Log expense'
    await api(context, 'PATCH', `${base}/${app.id}`, { version, definition })
    for (const title of ['Costs', 'Inventory', 'Invoices', 'Schedule']) {
      await api(context, 'POST', base, { name: title, definition: expenses.definition })
    }
    await api(context, 'PATCH', '/api/me', { locale: 'pt-BR' })
    await page.goto('/w/1/apps')
    const index = page.locator('.apps-index')
    const rows = index.getByRole('listitem')
    const long = rows.filter({ hasText: name })
    await long.getByRole('link', { name: 'Abrir app' }).waitFor()
    await long.getByRole('link', { name: 'Editar rascunho' }).waitFor()
    const first = await rows.first().boundingBox()
    const second = await rows.nth(1).boundingBox()
    const pane = await index.boundingBox()
    const list = await index.locator('.ui-page-inner').boundingBox()
    assert.ok(Math.abs(list.width - 2080) < 1.5, 'a busy list uses twice the list measure')
    assert.ok(Math.abs(list.x + list.width / 2 - (pane.x + pane.width / 2)) < 2, 'the two columns are centered')
    assert.equal(first.y, second.y)
    assert.ok(first.x + first.width < second.x)
    await page.addStyleTag({ content: 'html { font-size: 20px; }' })
    for (const [width, height] of [
      [820, 1024],
      [844, 390],
      [390, 844],
      [320, 640],
    ]) {
      await page.setViewportSize({ width, height })
      await page.locator('.desk-narrow').waitFor()
      await long.waitFor()
      await index.evaluate((el) => {
        el.dir = 'rtl'
      })
      assert.ok(await index.evaluate((el) => el.scrollWidth <= el.clientWidth), `no overflow at ${width}`)
      assert.deepEqual(await smallTargets(page, '.apps-index .ui-button, .apps-index .ui-icon-button'), [])
      await long.scrollIntoViewIfNeeded()
      const box = await long.boundingBox()
      assert.ok(box.x >= 0 && box.x + box.width <= width)
      assert.ok(
        await long.locator('a,button').evaluateAll((els) =>
          els.every((el) => {
            const bounds = el.closest('li').getBoundingClientRect()
            const r = el.getBoundingClientRect()
            return r.left >= bounds.left && r.right <= bounds.right
          }),
        ),
      )
    }
  },
  {
    viewport: { width: 2560, height: 1080 },
    touch: true,
    contextOptions: { colorScheme: 'dark', reducedMotion: 'reduce' },
  },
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
        ([id, spaceId, conversationCreatedAt]) => {
          localStorage.setItem('taskto:drafts-of', '1')
          localStorage.setItem(`taskto:builder:1:1:${id}`, JSON.stringify({ space: spaceId, conversationCreatedAt }))
        },
        [conversation.id, space.id, conversation.created_at],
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
      ([id, spaceId, conversationCreatedAt]) => {
        localStorage.setItem('taskto:drafts-of', '1')
        localStorage.setItem(`taskto:builder:1:1:${id}`, JSON.stringify({ space: spaceId, conversationCreatedAt }))
      },
      [conversation.id, space.id, conversation.created_at],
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

async function reminderButtons(page) {
  for (const name of ['Back', 'Add']) await page.getByRole('button', { name, exact: true }).waitFor()
  return page.getByRole('button', { name: /^(Back|Add)$/ }).evaluateAll((buttons) =>
    Object.fromEntries(
      buttons.map((button) => {
        const { x, y } = button.getBoundingClientRect()
        return [button.textContent.trim(), { x, y }]
      }),
    ),
  )
}

function assertSideBySide({ Back: back, Add: add }) {
  assert.ok(Math.abs(back.y - add.y) < 2, `Back is at ${back.y} and Add at ${add.y}: they stack`)
  assert.ok(add.x > back.x, 'Add follows Back on the same row')
}

async function arrangeReminderButtons(page, direction) {
  await page.getByRole('button', { name: 'Back', exact: true }).evaluate((back, flexDirection) => {
    let row = back.parentElement
    while (!row.textContent.includes('Add')) row = row.parentElement
    row.style.flexDirection = flexDirection
  }, direction)
}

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
    const dictation = await holdReply(page, 'GET', /\/dictation$/)
    await page.getByRole('button', { name: 'New reminder' }).click()
    await dictation.waitForHeld()
    const loading = await reminderButtons(page)
    assertSideBySide(loading)
    dictation.release()
    for (const field of ['What?', 'Notes'])
      await page.getByRole('button', { name: `Dictate into ${field}`, exact: true }).waitFor()
    const ready = await reminderButtons(page)
    assertSideBySide(ready)
    assert.deepEqual(ready, loading, 'the form stays still when dictation becomes ready')

    await arrangeReminderButtons(page, 'column')
    const stacked = await reminderButtons(page)
    assert.throws(() => assertSideBySide(stacked), /they stack/)
    await arrangeReminderButtons(page, 'row-reverse')
    const reversed = await reminderButtons(page)
    assert.throws(() => assertSideBySide(reversed), /Add follows Back/)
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
