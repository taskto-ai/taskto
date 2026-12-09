import assert from 'node:assert/strict'
import { addExpense, api, installExpenseTracker, owner, scenario, setUp, smallTargets } from '../support.mjs'

const kanbanDefinition = {
  components: [
    {
      id: 'root',
      component: 'Kanban',
      items: { path: '/items' },
      field: 'status',
      title: 'title',
      label: 'Deals',
      move: 'set_status',
    },
  ],
  collection: {
    fields: [
      { name: 'title', type: 'string', required: true, max_length: 100 },
      {
        name: 'status',
        type: 'choice',
        required: true,
        options: ['open', 'done'],
        option_labels: { open: 'Open', done: 'Done' },
      },
    ],
  },
  actions: {
    add: { kind: 'insert' },
    set_status: { kind: 'update' },
  },
}

scenario('a kanban card moved with the menu stays moved after a reload', async (s) => {
  const { page, context } = s
  await setUp(s)
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const space = spaces.find((item) => item.kind === 'private')
  const base = `/api/workspaces/1/spaces/${space.id}/apps`
  const created = await api(context, 'POST', base, { name: 'Deals', definition: kanbanDefinition })
  await api(context, 'POST', `${base}/${created.id}/publish`, { version: created.version, acknowledge: [] })
  const app = `${base}/${created.id}`
  await api(context, 'POST', `${app}/actions`, {
    name: 'add',
    surfaceId: `app-${created.id}`,
    sourceComponentId: 'root',
    timestamp: new Date().toISOString(),
    context: { title: 'Call the bank', status: 'open' },
  })
  await page.goto(`/w/1/apps/${space.id}-${created.id}`)
  const open = page.getByRole('list', { name: /^Open/ })
  await open.getByRole('heading', { name: 'Call the bank', exact: true }).waitFor()
  await open.getByRole('button', { name: 'Move to Call the bank' }).click()
  await page.getByRole('menuitem', { name: 'Move to Done' }).click()
  await page.getByRole('list', { name: /^Done/ }).getByRole('heading', { name: 'Call the bank', exact: true }).waitFor()
  await page.reload()
  await page.getByRole('list', { name: /^Done/ }).getByRole('heading', { name: 'Call the bank', exact: true }).waitFor()
  const { records } = await api(context, 'GET', `${app}/records`)
  assert.equal(records[0].data.status, 'done')
})

const leadsFormDefinition = {
  collection: {
    fields: [
      { name: 'name', type: 'string', required: true, max_length: 100 },
      { name: 'message', type: 'string', max_length: 500 },
    ],
  },
  actions: { save: { kind: 'insert' } },
  entry: 'form',
  screens: [
    {
      name: 'form',
      root: 'layout',
      components: [
        { id: 'layout', component: 'Column', children: ['name', 'message', 'submit', 'label'] },
        { id: 'name', component: 'TextField', label: 'Your name', value: { path: '/draft/name' } },
        { id: 'message', component: 'TextField', label: 'Message', value: { path: '/draft/message' } },
        { id: 'label', component: 'Text', text: 'Send' },
        {
          id: 'submit',
          component: 'Button',
          child: 'label',
          action: {
            event: {
              name: 'save',
              context: { name: { path: '/draft/name' }, message: { path: '/draft/message' } },
            },
          },
        },
      ],
    },
  ],
}

scenario(
  'a form is published from the app’s panel, filled in with no session, and its record and notice reach the publisher',
  async (s) => {
    const { page, context, browser, base } = s
    await setUp(s)
    await api(context, 'PATCH', '/api/workspaces/1', { public_links: 'on' })
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((item) => item.kind === 'private')
    const apps = `/api/workspaces/1/spaces/${space.id}/apps`
    const created = await api(context, 'POST', apps, { name: 'Leads', definition: leadsFormDefinition })

    await page.getByRole('link', { name: 'Apps', exact: true }).click()
    await page.getByRole('button', { name: 'More actions for Leads' }).click()
    await page.getByRole('menuitem', { name: 'Publish…' }).click()
    const panel = page.getByRole('dialog', { name: 'Publish Leads' })
    await panel.getByRole('button', { name: 'Publish', exact: true }).click()
    await panel.getByText(/Published as release 1\./).waitFor()
    await panel.getByRole('button', { name: 'Set up a public form…' }).click()
    const dialog = page.getByRole('dialog', { name: 'Publish a form' })
    const row = dialog.getByRole('region', { name: 'form' })
    await row.getByRole('radio', { name: 'Public', exact: true }).check()
    await row.getByRole('button', { name: 'Publish', exact: true }).click()
    const link = await row.getByLabel('Link to the published page').inputValue()
    assert.match(link, new RegExp(`^${base}/p/`))

    const visitor = await browser.newContext({ baseURL: base, viewport: { width: 1280, height: 900 } })
    const seen = await visitor.newPage()
    await seen.goto(link)
    await seen.getByRole('textbox', { name: 'Your name' }).fill('Ada Lovelace')
    await seen.getByRole('textbox', { name: 'Message' }).fill('Call me back')
    await seen.getByRole('button', { name: 'Send' }).click()
    await seen.getByText('Thank you', { exact: true }).waitFor()
    await seen.getByText('Your answer was sent.').waitFor()
    assert.deepEqual(await visitor.cookies(), [], 'the visitor has no session or cookie')
    await visitor.close()

    const { records } = await api(context, 'GET', `${apps}/${created.id}/records`)
    assert.equal(records.length, 1)
    assert.equal(records[0].data.name, 'Ada Lovelace')
    assert.equal(records[0].data.message, 'Call me back')
    assert.equal(records[0].created_by.id, 0, 'no person made the record')
    assert.equal(records[0].created_by.system.kind, 'publication')

    const { notifications } = await api(context, 'GET', '/api/workspaces/1/notifications')
    assert.equal(notifications.filter((n) => n.kind === 'publication_form').length, 1)
    await page.goto('/w/1/notifications')
    await page.getByText('Your form Leads has a new submission in Leads').waitFor()
  },
  { publicUrl: true },
)

scenario('a template is installed, published, and a record is added to it', async (s) => {
  const { page, context } = s
  await setUp(s)
  const app = await installExpenseTracker(s)

  assert.deepEqual((await api(context, 'GET', app.records)).records, [])

  await addExpense(page, { what: 'Team lunch', amount: 42 })
  await page.getByText('Team lunch').waitFor()

  const { records } = await api(context, 'GET', app.records)
  assert.equal(records.length, 1)
  assert.equal(records[0].data.description, 'Team lunch')
  assert.equal(Number(records[0].data.amount), 42)
  assert.equal(records[0].created_by.name, 'Owner')
  await page.reload()
  await page.getByText('Team lunch').waitFor()
})

scenario('a refused submit shows its error in view with focus, and a saved record says so', async (s) => {
  const { page } = s
  await setUp(s)
  await page.setViewportSize({ width: 1280, height: 420 })
  await installExpenseTracker(s)

  await page.getByRole('button', { name: 'New expense' }).click()
  await page.getByRole('textbox', { name: 'What was it for?' }).waitFor()
  await page.getByRole('spinbutton', { name: 'Amount' }).waitFor()
  await page.getByRole('button', { name: 'Save expense' }).scrollIntoViewIfNeeded()
  await page.getByRole('button', { name: 'Save expense' }).click()

  const alert = page.getByRole('alert')
  await alert.waitFor()
  assert.match(await alert.textContent(), /is required/)
  await page.waitForFunction(() => document.activeElement?.classList.contains('ui-app-error'))
  assert.ok(await alert.isVisible())
  const box = await alert.boundingBox()
  assert.ok(box.y >= 0 && box.y + box.height <= 420, `the error is out of view: ${JSON.stringify(box)}`)
  const invalid = await page.locator('[aria-invalid="true"]').count()
  assert.ok(invalid >= 1, 'no field is marked invalid')

  await page.getByRole('textbox', { name: 'What was it for?' }).fill('Team lunch')
  await page.getByLabel('Amount').fill('42')
  await page.getByLabel('Date').fill('2026-11-20')
  await page.getByRole('button', { name: 'Food', exact: true }).click()
  await page.getByRole('button', { name: 'Save expense' }).click()
  await page.getByText('Team lunch').waitFor()
  const saved = page.locator('[aria-live="polite"]').filter({ hasText: 'Saved.' })
  await saved.waitFor()
  assert.ok(await saved.isVisible())
  assert.equal(await page.getByRole('alert').count(), 0)
  assert.equal(await page.locator('[aria-invalid="true"]').count(), 0)
})

async function reopenInWindow(page, window) {
  await window.waitForLoadState('load')
  await Promise.all([
    window.waitForEvent('framenavigated', (frame) => frame === window.mainFrame()),
    page.getByRole('button', { name: 'Open in a new window' }).click(),
  ])
  await window.waitForLoadState('load')
}

scenario(
  'an app opens on its own in a window and at its address, signed in, and is not found by someone else',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { records } = await installExpenseTracker(s)
    const [, spaceId, appId] = /spaces\/(\d+)\/apps\/(\d+)\//.exec(records)
    const run = `/w/1/run/${spaceId}-${appId}`
    await addExpense(page, { what: 'Team lunch', amount: 42 })
    await page.getByText('Team lunch').waitFor()

    const [popup] = await Promise.all([
      page.waitForEvent('popup'),
      page.getByRole('button', { name: 'Open in a new window' }).click(),
    ])
    await popup.getByRole('button', { name: 'New expense' }).waitFor()
    assert.equal(new URL(popup.url()).pathname, run)
    assert.equal(await popup.getByRole('navigation', { name: 'Sections' }).count(), 0)
    assert.equal(await popup.getByRole('link', { name: 'All apps' }).count(), 0)
    assert.equal(await popup.title(), 'Expense tracker · taskto.ai')
    await popup.getByText('Team lunch').waitFor()
    assert.equal(await popup.evaluate(() => window.opener), null)
    assert.equal(await popup.evaluate(() => window.name), `taskto-app-${spaceId}-${appId}`)

    const windows = context.pages().length
    let another = false
    context.on('page', () => {
      another = true
    })
    await reopenInWindow(page, popup)
    assert.equal(new URL(popup.url()).pathname, run)
    await popup.getByRole('button', { name: 'New expense' }).waitFor()
    assert.equal(another, false, 'a second click opens no second window')
    assert.equal(context.pages().length, windows)
    assert.equal(await popup.evaluate(() => window.opener), null)

    const elsewhere = new URL(page.url())
    elsewhere.hostname = 'localhost'
    elsewhere.pathname = '/healthz'
    await popup.goto(elsewhere.href)
    const [reopened] = await Promise.all([
      page.waitForEvent('popup'),
      page.getByRole('button', { name: 'Open in a new window' }).click(),
    ])
    await reopened.getByRole('button', { name: 'New expense' }).waitFor()
    assert.equal(new URL(reopened.url()).pathname, run)
    assert.equal(await reopened.evaluate(() => window.opener), null)
    assert.equal(new URL(popup.url()).pathname, '/healthz', 'the window that left the app is not touched')
    await popup.close()
    await reopenInWindow(page, reopened)
    assert.equal(new URL(reopened.url()).pathname, run)
    assert.equal(context.pages().length, windows, 'the new window is the one that is reused')
    assert.equal(await reopened.evaluate(() => window.opener), null)
    await reopened.close()

    await page.goto(run)
    await page.getByRole('heading', { level: 1, name: 'Expense tracker' }).waitFor()
    await page.getByRole('button', { name: 'New expense' }).waitFor()
    assert.equal(await page.getByRole('navigation', { name: 'Sections' }).count(), 0)
    assert.equal(new URL(page.url()).pathname, run)
    await page.getByRole('link', { name: 'Open in taskto' }).click()
    await page.getByRole('navigation', { name: 'Sections' }).waitFor()
    assert.equal(new URL(page.url()).pathname, `/w/1/apps/${spaceId}-${appId}`)

    const invite = await api(context, 'POST', '/api/workspaces/1/invites', { email: 'bob@example.com', role: 'member' })
    await context.clearCookies()
    await page.goto(run)
    await page.getByRole('heading', { name: 'Sign in' }).waitFor()
    await page.getByLabel('Email').fill(owner.email)
    await page.getByLabel('Password', { exact: true }).fill(owner.password)
    await page.getByRole('button', { name: 'Sign in' }).click()
    await page.getByRole('button', { name: 'New expense' }).waitFor()
    assert.equal(new URL(page.url()).pathname, run)
    assert.equal(await page.getByRole('navigation', { name: 'Sections' }).count(), 0)

    await context.clearCookies()
    await api(context, 'POST', '/api/invites/accept', { token: invite.token, name: 'Bob', password: owner.password })
    await page.goto(run)
    await page.getByText('This app wasn’t found').waitFor()
    assert.equal(await page.getByText('Team lunch').count(), 0)
    assert.equal(await page.getByRole('button', { name: 'New expense' }).count(), 0)
    assert.equal(new URL(page.url()).pathname, run)
    const refused = await context.request.get(records)
    assert.ok(!refused.ok(), 'the server refuses the other person the records')
  },
)

scenario(
  'a template whose draft declares an integration slot is not published without approval, and every other template is',
  async (s) => {
    const { context } = s
    await setUp(s)
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((x) => x.kind === 'private')
    const spacePath = `/api/workspaces/1/spaces/${space.id}`
    const { templates } = await api(context, 'GET', '/api/workspaces/1/app-templates')
    const declared = []
    const plain = []
    for (const template of templates.filter((t) => !t.needs_board)) {
      const app = await api(context, 'POST', `${spacePath}/app-templates/${template.id}/install`, {})
      const slots = Object.keys(app.draft?.integrations ?? {})
      const sources = Object.keys(app.draft?.data_sources ?? {})
      const res = await context.request.fetch(`${spacePath}/apps/${app.id}/publish`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        data: JSON.stringify({ version: app.version, acknowledge: [] }),
      })
      if (slots.length > 0) {
        assert.equal(res.status(), 409, `${template.id} declares ${slots} and was published`)
        assert.equal((await res.json()).code, 'app_integration_unapproved')
        declared.push(template.id)
      } else if (sources.length > 0) {
        assert.equal(res.status(), 409, `${template.id} declares data sources ${sources} and was published`)
        assert.equal((await res.json()).code, 'app_data_source_unapproved')
      } else {
        assert.ok(res.ok(), `${template.id} declares no slot and was refused: ${res.status()} ${await res.text()}`)
        plain.push(template.id)
      }
    }
    assert.ok(declared.length > 0, 'no bundled template declares an integration slot any more: review the screens seed')
    assert.ok(plain.length > 0, 'no bundled template publishes without approval')
  },
)

scenario('an icon of joined pictographs stays inside its avatar in the list of apps', async (s) => {
  const { page, context } = s
  await setUp(s)
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const space = spaces.find((x) => x.kind === 'private')
  const spacePath = `/api/workspaces/1/spaces/${space.id}`
  const { templates } = await api(context, 'GET', '/api/workspaces/1/app-templates')
  const template = templates.find((t) => t.name === 'Expense tracker')
  const app = await api(context, 'POST', `${spacePath}/app-templates/${template.id}/install`, {})
  const joined = '🧾‍🧾‍🧾‍🧾🏻'
  await api(context, 'PATCH', `${spacePath}/apps/${app.id}`, { version: app.version, icon: joined })

  await page.getByRole('link', { name: 'Apps', exact: true }).click()
  const avatar = page.locator('.apps-avatar-icon').first()
  await avatar.waitFor()
  const measured = await avatar.evaluate((el) => {
    const range = document.createRange()
    range.selectNodeContents(el)
    return {
      overflow: getComputedStyle(el).overflow,
      box: el.getBoundingClientRect().width,
      glyphs: range.getBoundingClientRect().width,
    }
  })
  assert.ok(
    measured.glyphs > measured.box,
    `the icon is not wider than its avatar (${JSON.stringify(measured)}): the test no longer exercises the overflow`,
  )
  assert.equal(measured.overflow, 'hidden')
  const before = await avatar.boundingBox()
  assert.ok(before.width <= 44, `the avatar grew to ${before.width}px`)
})

scenario(
  'the one-person admin approves what an app reads and publishes it in one step, and it shows a number',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((x) => x.kind === 'private')
    const spacePath = `/api/workspaces/1/spaces/${space.id}`
    const { templates } = await api(context, 'GET', '/api/workspaces/1/app-templates')
    const template = templates.find((t) => t.name === 'Expense tracker')
    const installed = await api(context, 'POST', `${spacePath}/app-templates/${template.id}/install`, {})
    const draft = (await api(context, 'GET', `${spacePath}/apps/${installed.id}`)).draft
    const definition = structuredClone(draft)
    delete definition.definition_version
    delete definition.requires
    const entry = definition.screens.find((sc) => sc.name === definition.entry)
    entry.components.push({
      id: 'storage',
      component: 'Stat',
      label: 'Storage used (MB)',
      value: { path: '/_sources/usage/used_mb' },
    })
    entry.components.find((c) => c.id === entry.root).children.push('storage')
    definition.data_sources = { usage: { kind: 'storage_usage', read: ['used_mb'] } }
    await api(context, 'PATCH', `${spacePath}/apps/${installed.id}`, { version: installed.version, definition })

    await page.getByRole('link', { name: 'Apps', exact: true }).click()
    await page.getByRole('button', { name: 'More actions for Expense tracker' }).click()
    await page.getByRole('menuitem', { name: 'Publish…' }).click()
    const panel = page.getByRole('dialog', { name: 'Publish Expense tracker' })
    await panel.getByText('Data this app reads').waitFor()
    assert.equal(await panel.getByRole('button', { name: 'Publish', exact: true }).count(), 0)
    await panel.getByRole('button', { name: 'Approve and publish…' }).click()
    const dialog = page.getByRole('dialog', { name: 'Approve and publish' })
    await dialog.getByText(/Reads each person’s storage use and quota/).waitFor()
    await dialog.getByRole('button', { name: 'Approve and publish' }).click()
    await panel.getByText(/Published as release 1\./).waitFor()
    await page.keyboard.press('Escape')

    await page.getByRole('link', { name: 'Open Expense tracker' }).click()
    const value = page.locator('.ui-stat', { hasText: 'Storage used (MB)' }).locator('.ui-stat-value')
    await value.waitFor()
    assert.match((await value.textContent()) ?? '', /^\d+(\.\d)?$/)

    const approvals = await api(context, 'GET', '/api/workspaces/1/data-source-approvals?status=approved')
    assert.equal(approvals.approvals.length, 1)
    assert.equal(approvals.approvals[0].kind, 'storage_usage')
  },
)

scenario(
  'a filter chip with a very long field label wraps and keeps its Remove button inside the records panel on a phone',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((x) => x.kind === 'private')
    const spacePath = `/api/workspaces/1/spaces/${space.id}`
    const { templates } = await api(context, 'GET', '/api/workspaces/1/app-templates')
    const template = templates.find((t) => t.name === 'Expense tracker')
    const installed = await api(context, 'POST', `${spacePath}/app-templates/${template.id}/install`, {})
    const long = 'W'.repeat(160)
    const definition = JSON.parse(JSON.stringify(installed.draft))
    const date = definition.screens.flatMap((x) => x.components).find((c) => c.id === 'new-date')
    date.label = long
    const edited = await api(context, 'PATCH', `${spacePath}/apps/${installed.id}`, {
      version: installed.version,
      definition,
    })
    await api(context, 'POST', `${spacePath}/apps/${installed.id}/publish`, {
      version: edited.version,
      acknowledge: [],
    })
    await page.setViewportSize({ width: 320, height: 700 })
    await page.goto(`/w/1/apps/${space.id}-${installed.id}`)
    await page.getByRole('button', { name: 'New expense' }).click()
    await page.getByRole('textbox', { name: 'What was it for?' }).fill('Team lunch')
    await page.getByLabel('Amount').fill('42')
    await page.getByLabel(long).fill('2026-11-20')
    await page.getByRole('button', { name: 'Food', exact: true }).click()
    await page.getByRole('button', { name: 'Save expense' }).click()
    await page.getByText('Team lunch').waitFor()

    await page.getByRole('button', { name: 'Records and history' }).click()
    const form = page.getByRole('form', { name: 'Filter the records' })
    await form.getByLabel('Field').selectOption('spent_on')
    await form.getByLabel('Value').fill('2026-11-20')
    await form.getByRole('button', { name: 'Add filter' }).click()
    const remove = page.getByRole('list', { name: 'Filters in use' }).getByRole('button', { name: /^Remove filter/ })
    await remove.waitFor()

    const button = await remove.boundingBox()
    const panel = await page.locator('.ui-records').boundingBox()
    const viewport = page.viewportSize()
    assert.ok(
      button.x >= 0 && button.x + button.width <= viewport.width,
      `Remove is outside the screen: ${JSON.stringify(button)}`,
    )
    assert.ok(
      button.x >= panel.x && button.x + button.width <= panel.x + panel.width,
      `Remove is outside the panel: ${JSON.stringify({ button, panel })}`,
    )
    const text = await remove.locator('xpath=ancestor::li[1]/span[1]').evaluate((el) => ({
      needed: el.scrollWidth,
      shown: el.clientWidth,
    }))
    assert.ok(text.needed <= text.shown, `the filter's label is clipped, not wrapped: ${JSON.stringify(text)}`)
    const field = await form.getByLabel('Field').boundingBox()
    assert.ok(
      field.x >= panel.x && field.x + field.width <= panel.x + panel.width,
      `the Field list is outside the panel: ${JSON.stringify({ field, panel })}`,
    )
    await remove.click()
    await page.getByRole('list', { name: 'Filters in use' }).waitFor({ state: 'detached' })
  },
)

scenario(
  'on a phone the photo buttons and the signature’s way of signing are 44px high',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((sp) => sp.kind === 'private').id
    const text = (id, value) => ({ id, component: 'Text', text: value })
    const app = await api(context, 'POST', `/api/workspaces/1/spaces/${space}/apps`, {
      name: 'Site visit',
      definition: {
        screens: [
          {
            name: 'main',
            root: 'main-root',
            components: [
              { id: 'main-root', component: 'Column', children: ['photos', 'signed', 'save'] },
              {
                id: 'photos',
                component: 'PhotoInput',
                field: 'photos',
                label: 'Photos of the site',
                value: { path: '/draft/photos' },
              },
              {
                id: 'signed',
                component: 'SignatureInput',
                field: 'signed',
                label: 'Your signature',
                value: { path: '/draft/signed' },
              },
              {
                id: 'save',
                component: 'Button',
                variant: 'primary',
                child: 'save-label',
                action: {
                  event: {
                    name: 'add',
                    context: { photos: { path: '/draft/photos' }, signed: { path: '/draft/signed' } },
                  },
                },
              },
              text('save-label', 'Save the visit'),
            ],
          },
        ],
        entry: 'main',
        collection: {
          fields: [
            { name: 'photos', type: 'attachment', max_files: 3 },
            { name: 'signed', type: 'signature' },
          ],
        },
        actions: { add: { kind: 'insert' } },
      },
    })
    await api(context, 'POST', `/api/workspaces/1/spaces/${space}/apps/${app.id}/publish`, {
      version: app.version,
      acknowledge: [],
    })
    await page.setViewportSize({ width: 390, height: 844 })
    await page.goto(`/w/1/apps/${space}-${app.id}`)
    await page.getByText('Take a photo', { exact: true }).waitFor()
    assert.equal(await page.evaluate(() => matchMedia('(pointer: coarse)').matches), true)
    assert.deepEqual(await smallTargets(page, '.ui-capture input, .ui-capture button, .ui-capture label'), [])
    const faces = await page.locator('.ui-capture .ui-segmented').evaluateAll((groups) =>
      groups.flatMap((group) => {
        const cs = getComputedStyle(group)
        const inner =
          group.getBoundingClientRect().height - parseFloat(cs.paddingBlockStart) - parseFloat(cs.paddingBlockEnd)
        return [...group.querySelectorAll('.ui-segment-face')].map((face) => ({
          face: Math.round(face.getBoundingClientRect().height),
          inner: Math.round(inner),
        }))
      }),
    )
    assert.ok(faces.length >= 2, 'the signature choices are drawn')
    for (const f of faces)
      assert.equal(f.face, f.inner, 'a choice’s visible face is the control’s inner height, not its hit area')
  },
  { touch: true },
)
