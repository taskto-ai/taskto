import assert from 'node:assert/strict'
import { api, scenario, setUp, smallTargets } from '../support.mjs'

const home = '/api/workspaces/1/home'

scenario(
  'Home can be customized without apps, then keeps a built-in alongside a placed app widget',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    await page.goto('/w/1/home')
    assert.deepEqual((await api(context, 'GET', `${home}/available`)).apps, [])
    await page.getByRole('button', { name: 'Add to Home', exact: true }).click()
    const add = page.getByRole('button', { name: 'Add Boards to Home' })
    await add.waitFor()
    assert.deepEqual(await smallTargets(page, '.ui-home-composer button, .ui-home-customize button'), [])
    await add.click()
    const shortcuts = page.getByRole('navigation', { name: 'Workspace shortcuts' })
    await shortcuts.getByRole('link', { name: 'Boards' }).waitFor()
    assert.deepEqual((await api(context, 'GET', home)).built_ins, ['boards'])

    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((x) => x.kind === 'private')
    const apps = `/api/workspaces/1/spaces/${space.id}/apps`
    const app = await api(context, 'POST', apps, {
      name: 'Reference',
      definition: {
        entry: 'main',
        screens: [{ name: 'main', root: 'start', components: [{ id: 'start', component: 'Text', text: 'Reference' }] }],
        actions: { open: { kind: 'navigate', screen: 'main' } },
        contributions: { widgets: [{ id: 'reference', title: 'Reference widget', kind: 'shortcut' }] },
      },
    })
    await api(context, 'POST', `${apps}/${app.id}/publish`, { version: app.version, acknowledge: [] })
    const placement = await api(context, 'POST', `${home}/items`, {
      kind: 'widget',
      app_id: app.id,
      space_id: space.id,
      widget: 'reference',
    })

    await page.reload()
    const widget = page.getByRole('heading', { name: 'Reference widget' })
    await widget.waitFor()
    await shortcuts.getByRole('link', { name: 'Boards' }).waitFor()
    const composer = page.locator('.ui-home-composer')
    const widgets = page.locator('ul.ui-home-widgets')
    assert.ok((await widgets.boundingBox()).y > (await composer.boundingBox()).y)
    await page.setViewportSize({ width: 3440, height: 1440 })
    // The desktop desk replaces the phone pane. Measure the box and the grid in the same rendered frame.
    await page.waitForFunction(() => {
      const home = document.querySelector('.desk-pane[data-pane] .ui-home')
      const left = home?.querySelector('.ui-home-composer')?.getBoundingClientRect()
      const right = home?.querySelector('ul.ui-home-widgets')?.getBoundingClientRect()
      return left?.width && right?.width && right.y >= left.bottom && Math.abs(right.width - left.width) < 2
    })
    await page.setViewportSize({ width: 320, height: 800 })
    await page.getByRole('button', { name: 'Customize', exact: true }).click()
    await page.getByRole('button', { name: 'Remove Boards', exact: true }).click()
    await shortcuts.waitFor({ state: 'hidden' })
    assert.ok(await widget.isVisible())
    const after = await api(context, 'GET', home)
    assert.deepEqual(after.built_ins, [])
    assert.deepEqual(
      after.widgets.map((item) => item.id),
      [placement.id],
    )
  },
  { viewport: { width: 320, height: 800 }, touch: true },
)

scenario('Home retries a first message with the same request and opens the conversation in its desk tab', async (s) => {
  const { page } = s
  await setUp(s)

  const created = {
    id: 37,
    workspace_id: 1,
    title: 'Planning',
    role: 'owner',
    owner: { id: 1, name: 'Owner' },
    created_at: '2026-12-08T10:00:00Z',
    updated_at: '2026-12-08T10:00:00Z',
    pending_questions: 0,
    running: false,
  }
  let creates = 0
  const sends = []
  const accepted = new Map()
  await page.route(/\/api\/workspaces\/1\/conversations$/, (route) => {
    if (route.request().method() === 'GET') {
      return route.fulfill({ json: { conversations: creates > 1 ? [created] : [] } })
    }
    creates++
    if (creates === 1) return route.fulfill({ status: 503, json: { error: 'Agent is starting.' } })
    return route.fulfill({ status: 201, json: created })
  })
  await page.route('**/conversations/37', (route) => route.fulfill({ json: created }))
  await page.route('**/conversations/recent', (route) => route.fulfill({ json: { conversations: [created] } }))
  await page.route('**/conversations/37/messages', (route) => {
    const body = route.request().postDataJSON()
    sends.push(body)
    if (!accepted.has(body.request_id)) accepted.set(body.request_id, body.content)
    if (sends.length === 1) return route.abort('failed')
    return route.fulfill({ status: 202, json: {} })
  })
  await page.route('**/conversations/37/events', (route) => {
    const entries = [...accepted.values()].map((content, id) => ({
      id: id + 1,
      kind: 'pi.user',
      model: [{ role: 'user', content, timestamp: 1796731200000 }],
    }))
    return route.fulfill({
      contentType: 'text/event-stream',
      body: `data: ${JSON.stringify({ type: 'value', value: { entries, docs: { 'pi.live': {} } } })}\n\n`,
    })
  })

  await page.goto('/w/1/home')
  const composer = page.getByRole('region', { name: 'What’s next?' })
  const input = composer.getByRole('combobox', { name: 'Message' })
  const send = composer.getByRole('button', { name: 'Send', exact: true })
  await input.fill('Draft the agenda')
  await send.click()
  await composer.getByText(/The server answered, but the service is unavailable\./).waitFor()
  assert.equal(await composer.getByText('Agent is starting.', { exact: true }).count(), 0)
  assert.equal(await input.inputValue(), 'Draft the agenda')

  await input.press('Enter')
  await composer.getByText(/Can.t reach the server/).waitFor()
  await page.reload()
  await input.waitFor()
  assert.equal(await input.inputValue(), 'Draft the agenda')
  await send.click()
  await page.waitForURL('**/w/1/conversations/37')
  await page.locator('.desk-pane[aria-label="Planning"]').waitFor()
  await page.getByRole('link', { name: 'Planning', current: 'page' }).waitFor()
  await page.getByText('Draft the agenda', { exact: true }).waitFor()
  assert.equal(creates, 2)
  assert.equal(sends.length, 2)
  assert.ok(sends[0].request_id)
  assert.deepEqual(sends[0], sends[1])
  assert.deepEqual([...accepted.values()], ['Draft the agenda'])

  await page.goBack()
  await input.waitFor()
  assert.equal(await input.inputValue(), '')
  assert.equal(sends.length, 2)

  await page.getByRole('button', { name: 'Add to Home', exact: true }).click()
  await page.getByRole('button', { name: 'Add Recent conversations to Home' }).click()
  const recent = page.getByRole('region', { name: 'Recent conversations' })
  await recent.getByRole('link', { name: 'Planning' }).click()
  await page.waitForURL('**/w/1/conversations/37')
  assert.equal(sends.length, 2)
})

scenario(
  'Home fits the pane and a keyboard starter waits in the composer',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    await api(context, 'PATCH', '/api/me', { locale: 'pt-BR' })
    await page.route('**/workspaces/1/models', (route) =>
      route.fulfill({
        json: {
          providers: [{ provider: 'script', name: 'Script', scope: 'instance', models: [{ id: 'x', name: 'X' }] }],
        },
      }),
    )
    const posts = []
    page.on('request', (request) => {
      if (request.method() === 'POST' && request.url().includes('/conversations')) posts.push(request.url())
    })
    await page.goto('/w/1/home')
    // Crossing the desk breakpoint replaces the pane. Measure the new pane only
    // after its starter section has loaded.
    const mobile = page.locator('.desk-narrow .ui-home')
    const pane = page.locator('.desk-pane[data-pane] .ui-home')
    const starter = (home) => home.getByRole('button', { name: 'Planejar um projeto' })
    for (const [width, home] of [
      [320, mobile],
      [820, mobile],
      [1280, pane],
      [3440, pane],
    ]) {
      await page.setViewportSize({ width, height: 800 })
      await starter(home).waitFor()
      assert.ok(await home.evaluate((el) => el.scrollWidth <= el.clientWidth + 1))
    }
    const composer = pane.locator('.ui-home-composer')
    const sections = pane.locator('.ui-home-sections')
    const main = await composer.boundingBox()
    const cards = await sections.boundingBox()
    assert.ok(cards.y >= main.y + main.height && Math.abs(cards.width - main.width) < 2)
    await pane.evaluate((el) => {
      el.style.maxInlineSize = '320px'
      el.dir = 'rtl'
    })
    assert.ok(await pane.evaluate((el) => el.clientWidth <= 320 && el.scrollWidth <= el.clientWidth + 1))
    const narrow = await composer.boundingBox()
    assert.ok((await sections.boundingBox()).y >= narrow.y + narrow.height)
    await starter(pane).press('Enter')
    await page.waitForFunction(() => document.activeElement?.matches('.ui-home-composer textarea'))
    const input = pane.getByRole('combobox')
    assert.match(await input.inputValue(), /objetivo, a equipe e o prazo/)
    await input.fill('Plano')
    assert.deepEqual(posts, [])
  },
  { touch: true, contextOptions: { colorScheme: 'dark', reducedMotion: 'reduce' } },
)
