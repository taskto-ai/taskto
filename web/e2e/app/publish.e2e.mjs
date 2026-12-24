import assert from 'node:assert/strict'
import { api, scenario, setUp } from '../support.mjs'

const PLAN = '# Plan\n\nFirst copy, with [another document](other.md).\n\n'
const WIDE = `${'unbroken'.repeat(30)}\n\n\`\`\`\n${'a very long line of code '.repeat(12)}\n\`\`\`\n`

const fits = (page) => page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)

scenario(
  'a document is published to a link, read with no session at two widths, updated and withdrawn',
  async (s) => {
    const { page, context, browser, base } = s
    await setUp(s)

    await page.goto('/w/1/admin/general')
    const toggle = page.getByRole('switch', { name: 'Allow public links' })
    await toggle.click()
    await page.waitForFunction(async () => {
      const r = await fetch('/api/workspaces/1/publications')
      return (await r.json()).public_links === 'on'
    })
    await page.waitForFunction(() => document.querySelector('[role=switch]')?.checked === true)

    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((x) => x.kind === 'private')
    const doc = `/api/workspaces/1/spaces/${space.id}`
    const write = async (text) => {
      const url = `${doc}/docs/plan.md`
      const current = await context.request.get(url)
      const base_version = current.ok() ? (await current.json()).version : undefined
      await api(context, 'PUT', url, { content: text, base_version })
    }
    await write(PLAN + WIDE)

    await page.setViewportSize({ width: 390, height: 844 })
    await page.goto('/w/1/knowledge')
    await page
      .getByRole('list', { name: 'Documents' })
      .getByRole('button', { name: /^plan\.md/ })
      .click()
    await page.getByRole('button', { name: 'Share', exact: true }).click()
    const share = page.getByRole('dialog', { name: 'Share' })
    await share.getByRole('button', { name: 'Copy to team space' }).waitFor()
    await share.getByRole('button', { name: 'Publish to a link' }).click()
    const dialog = page.getByRole('dialog', { name: 'Publish to a link' })
    await dialog.getByLabel('Title of the page').fill('Plan')
    await dialog.getByRole('radio', { name: 'Anyone', exact: true }).check()
    const audience = dialog.getByRole('radio')
    await audience.first().waitFor()
    const targets = await audience.evaluateAll((options) =>
      options.map((option) => {
        const { width, height } = option.getBoundingClientRect()
        return { width, height }
      }),
    )
    assert.equal(targets.length, 3)
    assert.ok(
      targets.every(({ width, height }) => width >= 44 && height >= 44),
      JSON.stringify(targets),
    )
    await dialog.getByRole('button', { name: 'Publish' }).click()
    const link = await dialog.getByLabel('Link to the published page').inputValue()
    assert.match(link, new RegExp(`^${base}/p/`))

    const visitor = await browser.newContext({ baseURL: base, viewport: { width: 1280, height: 900 } })
    const seen = await visitor.newPage()
    const answer = await seen.goto(link)
    assert.equal(answer.headers()['referrer-policy'], 'no-referrer')
    assert.match(answer.headers()['x-robots-tag'], /noindex/)
    await seen.getByRole('heading', { level: 1, name: 'Plan' }).waitFor()
    await seen.getByText('First copy, with').waitFor()
    assert.equal(await seen.locator('main a').count(), 0, 'a link to another document is plain text')
    assert.equal(await seen.getByRole('navigation').count(), 0, 'no shell')
    assert.equal(await seen.getByText('Published with taskto.ai').isVisible(), true)
    assert.equal(await fits(seen), true, 'the page fits 1280px')
    assert.deepEqual(await visitor.cookies(), [], 'the visitor has no session or cookie')

    await seen.setViewportSize({ width: 390, height: 844 })
    assert.equal(await fits(seen), true, 'the page fits 390px')
    const footer = seen.getByText('Published with taskto.ai')
    await footer.scrollIntoViewIfNeeded()
    const box = await footer.boundingBox()
    assert.ok(box && box.x >= 0 && box.x + box.width <= 390, 'the footer is inside 390px')

    await write(`${PLAN}Second copy.\n`)
    await seen.reload()
    await seen.getByText('First copy, with').waitFor()
    assert.equal(await seen.getByText('Second copy.').count(), 0, 'an edit is not public until Update')
    await dialog.getByRole('button', { name: 'Close', exact: true }).last().click()
    await share.getByRole('button', { name: 'Publish to a link' }).click()
    const changed = dialog.getByText(/The saved document differs from the published copy/)
    await changed.waitFor()
    await dialog.getByRole('button', { name: 'Update to the current text' }).click()
    await changed.waitFor({ state: 'hidden' })
    await dialog.getByText(/^Published\. The copy was taken/).waitFor()
    await seen.reload()
    await seen.getByText('Second copy.').waitFor()

    await dialog.getByRole('button', { name: 'Withdraw' }).click()
    await page.getByRole('alertdialog').getByRole('button', { name: 'Withdraw' }).click()
    await dialog.getByLabel('Title of the page').waitFor()
    await seen.reload()
    await seen.getByRole('heading', { level: 1, name: 'This page isn’t available' }).waitFor()
    assert.equal(await seen.getByText('Second copy.').count(), 0)
    await dialog.getByRole('radio', { name: 'With password', exact: true }).check()
    await dialog.getByLabel('Password (8–128 characters)').fill('correct horse')
    await dialog.getByRole('button', { name: 'Publish' }).click()
    const protectedLink = await dialog.getByLabel('Link to the published page').inputValue()
    await seen.goto(protectedLink)
    await seen.getByRole('heading', { name: 'This page is protected' }).waitFor()
    const field = await seen.getByLabel('Password', { exact: true }).boundingBox()
    const unlock = await seen.getByRole('button', { name: 'Unlock' }).boundingBox()
    assert.ok(unlock.y >= field.y + field.height + 8, 'Unlock is below the field with room between')
    assert.ok(Math.abs(unlock.x - field.x) < 2, 'Unlock starts where the field starts')
    assert.ok(field.width <= 760, 'the form is inside the reading column')
    await seen.getByLabel('Password', { exact: true }).fill('correct horse')
    await seen.getByRole('button', { name: 'Unlock' }).click()
    await seen.getByText('Second copy.').waitFor()
    await visitor.close()
  },
  { publicUrl: true, touch: true },
)

scenario(
  'a static site uses its own script and pages without access to the parent',
  async (s) => {
    const { context, page } = s
    await setUp(s)
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const root = `/api/workspaces/1/spaces/${spaces.find((x) => x.kind === 'private').id}`
    for (const [name, data] of Object.entries({
      'index.html': '<script src="main.js"></script><a href="next.html">Next</a>',
      'main.js': "try {parent.document.title='bad'} catch {document.querySelector('a').textContent='Isolated'}",
      'next.html': '<h1>Next page</h1>',
    })) {
      const response = await context.request.put(`${root}/docs/site/${name}`, {
        headers: { 'Content-Type': 'application/octet-stream' },
        data,
      })
      assert.ok(response.ok(), String(response.status()))
    }
    const { url } = await api(context, 'POST', `${root}/publications`, {
      kind: 'document',
      subject: 'site/index.html',
      assets: ['main.js', 'next.html'],
      access: 'team',
    })
    await page.goto(url)
    const frame = page.frameLocator('iframe')
    await frame.getByText('Isolated').click({ timeout: 10000 })
    await frame.getByText('Next page').waitFor({ timeout: 10000 })
    assert.equal(await page.title(), 'index.html')
  },
  { publicUrl: true },
)

scenario(
  'a folder publication includes only checked files and its Published action prepares a draft',
  async (s) => {
    const { context, page } = s
    await setUp(s)
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const root = `/api/workspaces/1/spaces/${spaces.find((x) => x.kind === 'private').id}`
    for (const [name, data] of Object.entries({
      'index.html': '<script src="app.js"></script>',
      'app.js': 'document.title="copy"',
      'private.html': 'private',
    })) {
      const response = await context.request.put(`${root}/docs/site/${name}`, {
        headers: { 'Content-Type': 'application/octet-stream' },
        data,
      })
      assert.ok(response.ok(), String(response.status()))
    }
    await page.goto('/w/1/knowledge')
    await page.getByRole('button', { name: 'Actions for site', exact: true }).click({ timeout: 10000 })
    await page.getByRole('menuitem', { name: 'Publish folder as site' }).click()
    const dialog = page.getByRole('dialog', { name: 'Publish to a link' })
    await dialog.getByLabel('app.js').check({ timeout: 10000 })
    assert.equal(await dialog.getByLabel('private.html').isChecked(), false)
    await dialog.getByRole('button', { name: 'Publish', exact: true }).click()
    const link = await dialog.getByLabel('Link to the published page').inputValue()
    const snapshot = await api(context, 'GET', `/api/public/p/${link.split('/').at(-1)}`)
    assert.deepEqual(
      snapshot.files.map((f) => f.name),
      ['index.html', 'app.js'],
    )
    await dialog.getByRole('button', { name: 'Close', exact: true }).last().click()
    await page.getByRole('button', { name: 'More actions for Files & Docs' }).click()
    await page.getByRole('menuitem', { name: 'Published' }).click()
    const chats = '/api/workspaces/1/conversations'
    const chat = {
      id: 1,
      workspace_id: 1,
      owner: { id: 1, name: 'Owner' },
      role: 'owner',
      title: '',
      created_at: '2026-12-01T10:00:00Z',
      updated_at: '2026-12-01T10:00:00Z',
      archived_at: null,
      origin: null,
      model: { provider: 'p', model_id: 'script-1' },
    }
    await page.route(`**${chats}`, (route) =>
      route.request().method() === 'POST'
        ? route.fulfill({ status: 201, json: chat })
        : route.fulfill({ json: { conversations: [chat] } }),
    )
    await page.route(`**${chats}/1`, (route) => route.fulfill({ json: chat }))
    await page.route(`**${chats}/1/model`, (route) => route.fulfill({ json: chat.model }))
    await page.route(`**${chats}/1/members`, (route) => route.fulfill({ json: { members: [] } }))
    await page.route(`**${chats}/1/events`, (route) =>
      route.fulfill({
        headers: { 'Content-Type': 'text/event-stream' },
        body: 'data: {"type":"value","value":{"entries":[]}}\n\n',
      }),
    )
    await page.getByRole('button', { name: 'Ask about index.html' }).click({ timeout: 10000 })
    await page.getByRole('menuitem', { name: 'Who can open it' }).click()
    await page.waitForFunction(
      () =>
        [...document.querySelectorAll('textarea')].some((el) =>
          el.value.includes('review and change who can open this publication'),
        ),
      null,
      { timeout: 10000 },
    )
  },
  { publicUrl: true },
)
