import assert from 'node:assert/strict'
import { createServer } from 'node:http'
import { expect } from 'playwright/test'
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
  'a static site uses its own script, styles, picture and pages without access to the parent',
  async (s) => {
    const { context, page } = s
    await setUp(s)
    const url = await publishSite(context, await privateRoot(context), 'site', {
      'index.html':
        '<link rel="stylesheet" href="css/site.css"><script src="main.js"></script><img src="dot.gif" alt="Dot"><a href="next.html">Next</a>',
      'main.js': "try {parent.document.title='bad'} catch {document.querySelector('a').textContent='Isolated'}",
      'css/site.css': 'a { color: rgb(1, 2, 3) }',
      'dot.gif': Buffer.from('R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7', 'base64'),
      'next.html': '<h1>Next page</h1><a href="index.html">Back</a>',
    })
    const answer = await page.goto(url)
    assert.equal(answer.headers()['content-security-policy'], 'frame-src data:')
    const frame = page.frameLocator('iframe')
    const link = frame.getByText('Isolated')
    await expect(link).toHaveCSS('color', 'rgb(1, 2, 3)')
    await expect(frame.getByAltText('Dot')).toHaveJSProperty('naturalWidth', 1)
    await link.click()
    await frame.getByText('Next page').waitFor()
    await frame.getByText('Back').click()
    await link.waitFor()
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

async function publishSite(context, root, folder, files) {
  for (const [name, data] of Object.entries(files)) {
    const response = await context.request.put(`${root}/docs/${folder}/${name}`, {
      headers: { 'Content-Type': 'application/octet-stream' },
      data,
    })
    assert.ok(response.ok(), String(response.status()))
  }
  const { url } = await api(context, 'POST', `${root}/publications`, {
    kind: 'document',
    subject: `${folder}/index.html`,
    assets: Object.keys(files).filter((name) => name !== 'index.html'),
    access: 'team',
  })
  return url
}

async function privateRoot(context) {
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  return `/api/workspaces/1/spaces/${spaces.find((x) => x.kind === 'private').id}`
}

async function anotherSite() {
  const requests = []
  const server = createServer((request, response) => {
    requests.push(request.url)
    response.setHeader('Access-Control-Allow-Origin', '*')
    response.setHeader('Content-Type', 'text/html')
    response.end('<h1>Another site</h1>')
  })
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve))
  return {
    origin: `http://127.0.0.1:${server.address().port}`,
    requests,
    close: () => {
      server.closeAllConnections()
      server.close()
    },
  }
}

const inScript = (code) => `<h1>Start</h1><script>${code}</script>`

const addLink = (to, more = '') => `
  const link = document.createElement('a')
  link.href = ${JSON.stringify(to)}
  link.textContent = 'Leave'
  document.body.append(link)
  ${more}`

const addRefresh = (to) => `
  const refresh = document.createElement('meta')
  refresh.httpEquiv = 'refresh'
  refresh.content = ${JSON.stringify(`0;url=${to}`)}
  document.head.append(refresh)`

const throughDataPage = (to) => {
  const second = `<script>
    const image = new Promise((done) => {
      const img = new Image()
      img.onload = img.onerror = done
      img.src = ${JSON.stringify(`${to}-image`)}
    })
    const read = fetch(${JSON.stringify(`${to}-fetch`)}).catch(() => {})
    Promise.all([image, read]).then(() => { location.href = ${JSON.stringify(to)} })
  </script>`
  return `location.href = 'data:text/html,' + encodeURIComponent(${JSON.stringify(second).replaceAll('<', '\\u003c')})`
}

const WAYS_OUT = {
  script: (to) => inScript(`location.href = ${JSON.stringify(to)}`),
  replace: (to) => inScript(`location.replace(${JSON.stringify(to)})`),
  'clicked-link': (to) => inScript(addLink(to)),
  'scripted-link': (to) => inScript(addLink(to, 'link.click()')),
  refresh: (to) => inScript(addRefresh(to)),
  'data-page': (to) => inScript(throughDataPage(to)),
}

scenario(
  'a script, a link and a refresh of a published site cannot take its frame to another site',
  async (s) => {
    const { context, page, base } = s
    await setUp(s)
    const root = await privateRoot(context)
    const other = await anotherSite()
    try {
      await page.addInitScript(() => {
        window.blocked = []
        document.addEventListener('securitypolicyviolation', (event) => {
          window.blocked.push(`${event.effectiveDirective} ${event.blockedURI}`)
        })
      })
      for (const [way, html] of Object.entries(WAYS_OUT)) {
        const url = await publishSite(context, root, way, { 'index.html': html(`${other.origin}/${way}`) })
        for (const address of [url, `${url}/`]) {
          await page.goto(address)
          if (way === 'clicked-link') await page.frameLocator('iframe').getByText('Leave').click()
          await expect
            .poll(
              async () => ({
                blocked: (await page.evaluate(() => window.blocked)).some(
                  (entry) => entry.startsWith('frame-src ') && entry.includes(other.origin),
                ),
                arrived: other.requests,
              }),
              { message: `${way} at ${address.replace(base, '')}`, timeout: 10_000 },
            )
            .toEqual({ blocked: true, arrived: [] })
          assert.equal(page.url(), address, 'the page around the frame stays')
        }
      }
    } finally {
      other.close()
    }
  },
  { publicUrl: true },
)
