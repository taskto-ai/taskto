import assert from 'node:assert/strict'
import {
  api,
  DESK_SWITCHER,
  deskReady,
  focusOn,
  holdReply,
  inTime,
  newTab,
  openDesksList,
  owner,
  scenario,
  setUp,
  splitFromMenu,
} from '../support.mjs'

async function savedTabs(context, count) {
  for (let i = 0; i < 40; i++) {
    const { layout } = await api(context, 'GET', '/api/workspaces/1/desks/main')
    const tabs = JSON.stringify(layout).split('"path"').length - 1
    if (tabs === count) return layout
    await new Promise((resolve) => setTimeout(resolve, 250))
  }
  assert.fail(`the desk never held ${count} tabs`)
}

async function savedFocusOnFirstPane(context) {
  for (let i = 0; i < 40; i++) {
    const { layout } = await api(context, 'GET', '/api/workspaces/1/desks/main')
    if (layout?.focus && layout.focus === layout.root?.children?.[0].group) return
    await new Promise((resolve) => setTimeout(resolve, 250))
  }
  assert.fail('the desk never saved the focus on its first pane')
}

async function savedSplit(context) {
  for (let i = 0; i < 40; i++) {
    const { layout } = await api(context, 'GET', '/api/workspaces/1/desks/main')
    if (layout?.root?.split === 'row' && layout.root.children.length === 2) return true
    await new Promise((resolve) => setTimeout(resolve, 250))
  }
  return false
}

const tabNames = async (page) => (await page.getByRole('tab').allTextContents()).map((t) => t.trim())

async function tabsAre(page, names) {
  await page.waitForFunction((expected) => {
    const seen = [...document.querySelectorAll('[role=tab]')].map((t) => t.textContent?.trim())
    return seen.length === expected.length && seen.every((name, i) => [].concat(expected[i]).includes(name))
  }, names)
  return tabNames(page)
}

scenario(
  'the desk keeps its panes and tabs across a reload and another browser, and is each person’s own',
  async (s) => {
    const { page, context, base } = s
    await setUp(s)
    await page.goto('/w/1/home')
    const nav = page.getByRole('navigation', { name: 'Sections' })
    await deskReady(page)

    await nav.getByRole('link', { name: 'Boards', exact: true }).click()
    await newTab(page)
    await nav.getByRole('link', { name: 'Files & Docs', exact: true }).click()
    await page.getByRole('button', { name: 'Split to the side' }).first().click()
    await nav.getByRole('link', { name: 'Settings', exact: true }).click()
    assert.equal(await page.locator('.desk-pane').count(), 2)
    const built = await tabsAre(page, [['Boards', 'Personal'], 'Files & Docs', 'Profile'])
    await savedTabs(context, 3)
    const address = new URL(page.url()).pathname
    assert.equal(address, '/w/1/settings')

    await page.reload()
    await deskReady(page)
    await page.waitForFunction(() => document.querySelectorAll('.desk-pane').length === 2)
    const reloaded = ['Boards', ...built.slice(1)]
    assert.deepEqual(await tabsAre(page, reloaded), reloaded)
    assert.equal(new URL(page.url()).pathname, address)

    await nav.getByRole('link', { name: 'Apps', exact: true }).click()
    await page.waitForFunction(() => location.pathname === '/w/1/apps')
    await page.waitForFunction(
      (was) => document.querySelectorAll('[role=tab]')[2]?.textContent?.trim() !== was,
      built[2],
    )
    assert.deepEqual((await tabNames(page)).slice(0, 2), reloaded.slice(0, 2))
    await page.goBack()
    await page.waitForFunction(() => location.pathname === '/w/1/settings')
    assert.deepEqual(await tabsAre(page, reloaded), reloaded)
    const activated = answered(page, 200)
    await page.getByRole('tab', { name: 'Boards', exact: true }).click()
    await page.waitForFunction(() => location.pathname.startsWith('/w/1/boards'))
    await activated

    const again = await page
      .context()
      .browser()
      .newContext({ baseURL: base, viewport: { width: 1280, height: 900 } })
    const second = await again.newPage()
    await second.goto('/')
    await second.getByLabel('Email').fill(owner.email)
    await second.getByLabel('Password', { exact: true }).fill(owner.password)
    await second.getByRole('button', { name: 'Sign in' }).click()
    await second.waitForFunction(() => document.querySelectorAll('.desk-pane').length === 2)
    assert.equal(await second.locator('.desk-pane').count(), 2)
    assert.deepEqual(await tabsAre(second, ['Personal', ...built.slice(1)]), ['Personal', ...built.slice(1)])

    const invite = await api(context, 'POST', '/api/workspaces/1/invites', { email: 'bob@example.com', role: 'member' })
    const bob = await page
      .context()
      .browser()
      .newContext({ baseURL: base, viewport: { width: 1280, height: 900 } })
    await api(bob, 'POST', '/api/invites/accept', { token: invite.token, name: 'Bob', password: owner.password })
    const theirs = await bob.newPage()
    await theirs.goto('/w/1/home')
    await deskReady(theirs)
    assert.equal(await theirs.locator('.desk-pane').count(), 1)
    assert.deepEqual(await tabNames(theirs), [])
    assert.equal(await theirs.locator('.desk-pane').getAttribute('aria-label'), 'Home')
  },
  { viewport: { width: 1440, height: 900 } },
)

scenario('a collapsed pane stays mounted and can be restored after reloading the desk', async (s) => {
  const { page, context } = s
  await setUp(s)
  await page.goto('/w/1/home')
  await deskReady(page)
  await splitFromMenu(page)
  const menu = page.getByRole('button', { name: 'Pane actions and tabs' })
  await menu.last().click()
  await page.getByRole('menuitem', { name: 'Collapse pane' }).click()
  const expand = page.getByRole('button', { name: /^Expand / })
  await expand.waitFor()
  assert.equal(await page.locator('.desk-pane').count(), 2)
  assert.equal(await page.getByRole('tablist').count(), 1)
  const box = await expand.boundingBox()
  assert.ok(box.width >= 32 && box.width < 90)
  await savedTabs(context, 2)
  await savedFocusOnFirstPane(context)
  await page.reload()
  await expand.click()
  await menu.first().click()
  await page.getByRole('menuitem', { name: 'Maximize pane' }).click()
  assert.equal(await page.getByRole('tablist').count(), 1)
  await menu.first().click()
  await page.getByRole('menuitem', { name: 'Restore panes' }).click()
  assert.equal(await page.getByRole('tablist').count(), 2)
  await menu.first().click()
  await page.getByRole('menuitem', { name: 'Open the agent’s browser' }).click()
  await page.getByRole('region', { name: 'The agent’s browser' }).last().waitFor()
  assert.equal(new URL(page.url()).pathname, '/w/1/conversations/browser')
})

scenario('the collapsed sidebar names the current desktop beside its icon', async (s) => {
  const { page } = s
  await setUp(s)
  await deskReady(page)
  const switcher = page.locator('.ui-shell-desk-slot button')
  await switcher.click()
  await page.getByRole('menuitem', { name: 'New empty desktop' }).click()
  await page.getByRole('textbox', { name: 'Desktop name' }).fill('Acme')
  await page.getByRole('button', { name: 'Create', exact: true }).click()
  await switcher.filter({ hasText: 'Acme' }).waitFor()
  await page.getByRole('button', { name: 'Collapse the sidebar' }).click()
  await switcher.hover()
  const tip = page.locator('.ui-shell-desk-slot .ui-tooltip[data-open]')
  await tip.waitFor()
  assert.match(await tip.innerText(), /^Acme/)
  assert.equal(await tip.getAttribute('data-side'), 'inline-end')
})

scenario(
  'a named desk saved from the open layout comes back with the same tabs in another browser, and the main desk is its own',
  async (s) => {
    const { page, context, base } = s
    await setUp(s)
    await page.goto('/w/1/home')
    await deskReady(page)
    const nav = page.getByRole('navigation', { name: 'Sections' })
    await nav.getByRole('link', { name: 'Boards', exact: true }).click()
    await newTab(page)
    await nav.getByRole('link', { name: 'Files & Docs', exact: true }).click()
    await savedTabs(context, 2)
    const built = await tabNames(page)
    assert.equal(built.length, 2)

    const switcher = (p) => p.locator(DESK_SWITCHER).first()
    await switcher(page).click()
    await page.getByRole('menuitem', { name: 'Save this layout as a new desktop' }).click()
    await page.getByRole('textbox', { name: 'Desktop name' }).fill('Acme')
    await page.getByRole('button', { name: 'Create', exact: true }).click()
    await page.waitForFunction(() =>
      document.querySelector('.ui-shell-desk-slot button, .desk-bar button')?.textContent?.includes('Acme'),
    )
    const copy = await tabNames(page)
    assert.equal(copy.length, built.length)
    assert.ok(['Boards', built[0]].includes(copy[0]), copy[0])
    assert.deepEqual(copy.slice(1), built.slice(1))

    await switcher(page).click()
    await page.getByRole('menuitemradio', { name: 'Your main desktop' }).click()
    await page.waitForFunction(() =>
      document
        .querySelector('.ui-shell-desk-slot button, .desk-bar button')
        ?.textContent?.includes('Your main desktop'),
    )
    await page.getByRole('button', { name: 'Close Files & Docs' }).click()
    await savedTabs(context, 1)
    assert.deepEqual(await tabNames(page), [])

    const again = await page
      .context()
      .browser()
      .newContext({ baseURL: base, viewport: { width: 1440, height: 900 } })
    const second = await again.newPage()
    await second.goto('/')
    await second.getByLabel('Email').fill(owner.email)
    await second.getByLabel('Password', { exact: true }).fill(owner.password)
    await second.getByRole('button', { name: 'Sign in' }).click()
    await second.waitForFunction(() =>
      document
        .querySelector('.ui-shell-desk-slot button, .desk-bar button')
        ?.textContent?.includes('Your main desktop'),
    )
    assert.deepEqual(await tabNames(second), [])
    await switcher(second).click()
    await second.getByRole('menuitemradio', { name: 'Acme' }).click()
    await second.waitForFunction(() =>
      document.querySelector('.ui-shell-desk-slot button, .desk-bar button')?.textContent?.includes('Acme'),
    )
    const seen = await tabNames(second)
    assert.equal(seen.length, built.length)
    assert.ok(['Boards', built[0]].includes(seen[0]), seen[0])
    assert.deepEqual(seen.slice(1), built.slice(1))

    await switcher(second).click()
    await second.getByRole('menuitem', { name: 'Delete this desktop' }).click()
    await second.getByRole('alertdialog').getByRole('button', { name: 'Delete this desktop' }).click()
    await second.waitForFunction(() =>
      document
        .querySelector('.ui-shell-desk-slot button, .desk-bar button')
        ?.textContent?.includes('Your main desktop'),
    )
    const { desks } = await api(context, 'GET', '/api/workspaces/1/desks')
    assert.deepEqual(
      desks.map((d) => d.name),
      [''],
    )
  },
  { viewport: { width: 1440, height: 900 } },
)

scenario(
  'dragging a tab onto the end edge of its pane splits it there, and the split survives a reload',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    await page.goto('/w/1/home')
    await deskReady(page)
    const nav = page.getByRole('navigation', { name: 'Sections' })
    await newTab(page)
    await nav.getByRole('link', { name: 'Boards', exact: true }).click()
    await page.waitForFunction(() => document.querySelectorAll('[role=tab]').length === 2)
    await savedTabs(context, 2)
    assert.equal(await page.locator('.desk-pane').count(), 1)

    const moved = (await tabNames(page))[1]
    const pane = page.locator('.desk-pane')
    const box = await pane.boundingBox()
    await page
      .getByRole('tab')
      .nth(1)
      .dragTo(pane, { targetPosition: { x: box.width - 12, y: box.height / 2 } })
    await page.waitForFunction(() => document.querySelectorAll('.desk-pane').length === 2)
    assert.ok(await savedSplit(context))

    await page.reload()
    await page.waitForFunction(() => document.querySelectorAll('.desk-pane').length === 2)
    assert.equal(await page.locator('.desk-pane').nth(0).getByRole('tab').count(), 1)
    const second = page.locator('.desk-pane').nth(1).getByRole('tab')
    assert.equal(await second.count(), 1)
    assert.equal((await second.textContent()).trim(), moved)
  },
  { viewport: { width: 1440, height: 900 } },
)

scenario('below the wide breakpoint the page is drawn alone, as before', async (s) => {
  const { page } = s
  await setUp(s)
  await page.setViewportSize({ width: 820, height: 1000 })
  await page.goto('/w/1/boards')
  await page.getByRole('main').getByRole('heading', { level: 1 }).first().waitFor()
  assert.equal(await page.getByRole('tablist', { name: 'Tabs' }).count(), 0)
})

scenario(
  'six panes on the narrowest wide touch screen keep every tab and button at least 44 px and under a finger',
  async (s) => {
    const { page } = s
    await setUp(s)
    await page.goto('/w/1/home')
    await deskReady(page)
    assert.equal(await page.evaluate(() => matchMedia('(pointer: coarse)').matches), true)
    const split = page.getByRole('button', { name: 'Split to the side' })
    await splitFromMenu(page)
    for (let i = 0; i < 4; i++) await split.last().tap()
    await page.waitForFunction(() => document.querySelectorAll('.desk-pane').length === 6)
    const failures = await page.evaluate(() => {
      const bad = []
      for (const pane of document.querySelectorAll('.desk-pane')) {
        const box = pane.getBoundingClientRect()
        for (const el of pane.querySelectorAll(
          '.desk-strip [role=tab], .desk-strip button:not(.desk-tab-menu-hidden)',
        )) {
          const r = el.getBoundingClientRect()
          const name = el.getAttribute('aria-label') || el.textContent?.trim() || el.tagName
          if (r.width < 44 || r.height < 44) bad.push(`${name} is ${r.width}x${r.height}`)
          if (r.left < box.left - 1 || r.right > box.right + 1) bad.push(`${name} leaves its pane`)
          const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)
          if (hit !== el && !el.contains(hit)) bad.push(`${name} is covered`)
        }
      }
      return bad
    })
    assert.deepEqual(failures, [])
    const menus = page.getByRole('button', { name: /^Actions for/ })
    assert.equal(await menus.count(), 6)
    await menus.first().tap({ timeout: 2000 })
    await page.getByRole('menuitem', { name: 'Split to the side' }).waitFor()
    assert.equal(await page.getByRole('menuitem', { name: 'Split to the side' }).getAttribute('aria-disabled'), 'true')
    assert.equal(
      await page.getByRole('menuitem', { name: 'Move to the next pane' }).getAttribute('aria-disabled'),
      null,
    )
    await page.keyboard.press('Escape')
    await page.getByRole('button', { name: 'New tab' }).first().tap()
    await page.waitForFunction(() => document.querySelectorAll('[role=tab]').length === 7)
    const tucked = await page.evaluate(() =>
      [...document.querySelectorAll('.desk-tab-menu-hidden')].map((el) => {
        const r = el.getBoundingClientRect()
        return { width: r.width, tabIndex: el.tabIndex, opacity: getComputedStyle(el).opacity }
      }),
    )
    assert.equal(tucked.length, 1)
    assert.ok(tucked[0].width <= 2, `a tucked away tab menu button is ${tucked[0].width} px wide`)
    assert.equal(tucked[0].tabIndex, -1)
    assert.equal(tucked[0].opacity, '0')
  },
  { viewport: { width: 901, height: 768 }, touch: true },
)

scenario('closing a tab from the keyboard leaves the focus on a tab, or on the pane when the strip goes', async (s) => {
  const { page } = s
  await setUp(s)
  await page.goto('/w/1/home')
  await deskReady(page)
  await newTab(page)
  await page.getByRole('button', { name: 'Close Home' }).first().focus()
  await page.keyboard.press('Enter')
  await page.waitForFunction(() => document.querySelectorAll('[role=tab]').length === 0)
  await page.waitForFunction(() => document.activeElement?.classList.contains('desk-pane'))
})

scenario(
  'Shift+click and the Open beside button open a page in another pane and leave the page they came from',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((x) => x.kind === 'private')
    const written = await context.request.fetch(`/api/workspaces/1/spaces/${space.id}/docs/beside.md`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/octet-stream' },
      data: Buffer.from('# Beside\n'),
    })
    assert.ok(written.ok())
    await page.goto('/w/1/home')
    await deskReady(page)
    const nav = page.getByRole('navigation', { name: 'Sections' })
    const panes = () => page.locator('.desk-pane').count()

    await nav.getByRole('link', { name: 'Boards', exact: true }).click({ modifiers: ['Shift'] })
    await page.waitForFunction(() => document.querySelectorAll('.desk-pane').length === 2)
    await page.waitForFunction(() => location.pathname.startsWith('/w/1/boards'))
    assert.equal(await page.locator('.desk-pane[data-focused="true"]').count(), 1)
    assert.equal(await page.locator('.desk-pane').nth(1).getAttribute('data-focused'), 'true')
    assert.equal(await tabNames(page).then((t) => t[0]), 'Home')

    await page.goto(`/w/1/knowledge/${encodeURIComponent(`${space.id}:beside.md`)}`)
    await page.getByRole('button', { name: 'Open beside' }).waitFor()
    const before = await panes()
    const tabsBefore = Math.max((await tabNames(page)).length, 1)
    await page.getByRole('button', { name: 'Open beside' }).click()
    await page.waitForFunction((n) => document.querySelectorAll('.desk-pane').length > n, before)
    await page.waitForFunction((n) => document.querySelectorAll('[role=tab]').length === n + 1, tabsBefore)
    assert.ok(new URL(page.url()).pathname.includes('beside.md'))

    await page.setViewportSize({ width: 820, height: 1000 })
    await page.getByRole('main').getByRole('heading', { level: 1 }).first().waitFor()
    await page.waitForFunction(() => document.querySelectorAll('[role=tablist]').length === 0)
    assert.equal(await page.getByRole('button', { name: 'Open beside' }).count(), 0)
  },
  { viewport: { width: 1440, height: 900 } },
)

const desk = '/api/workspaces/1/desks/main'
const at = (name) => `/w/1/${name}`
const group = (id, active, tabs) => ({
  group: id,
  active,
  tabs: tabs.map(([tab, name]) => ({ id: tab, path: at(name) })),
})
const alone = (g) => ({ v: 1, focus: g.group, root: g })
const side = (left, right) => ({
  v: 1,
  focus: left.group,
  root: { split: 'row', sizes: [0.5, 0.5], children: [left, right] },
})
const place = (page, id) => page.locator(`[data-place="${id}"]`)
const editor = (page) => page.getByLabel('Edit the document').getByLabel('Text')
const draftText = (page) =>
  editor(page).evaluate((el) => (el instanceof HTMLTextAreaElement ? el.value : el.innerText.trim()))
const asking = (page) => page.getByRole('alertdialog', { name: 'Discard your changes' })
const nav = (page, name) => page.getByRole('navigation', { name: 'Sections' }).getByRole('link', { name, exact: true })
const pause = () => {
  let release
  const wait = new Promise((resolve) => {
    release = resolve
  })
  return { wait, release }
}

async function seed(s, layout) {
  await setUp(s)
  const { spaces } = await api(s.context, 'GET', '/api/workspaces/1/spaces')
  const space = spaces.find((x) => x.kind === 'private')
  await api(s.context, 'PUT', `/api/workspaces/1/spaces/${space.id}/docs/draft.md`, { content: '# Saved version\n' })
  const { version } = await api(s.context, 'GET', desk)
  await api(s.context, 'PUT', `${desk}/layout`, { version, layout })
}

async function draft(page) {
  await page
    .getByRole('list', { name: 'Documents' })
    .getByRole('button', { name: /^draft\.md/ })
    .click()
  await page.getByRole('button', { name: 'Edit', exact: true }).click()
  await editor(page).fill('unsaved draft')
}

const answered = (page, status) =>
  page.waitForResponse(
    (r) => r.url().endsWith(`${desk}/layout`) && r.request().method() === 'PUT' && r.status() === status,
  )

scenario('a refused Back across panes leaves the address, the focus and the history entry as they were', async (s) => {
  const { page, context } = s
  await setUp(s)
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const mine = spaces.find((space) => space.kind === 'private')
  await api(context, 'PUT', `/api/workspaces/1/spaces/${mine.id}/docs/draft.md`, { content: '# Saved' })
  const { version } = await api(context, 'GET', desk)
  const layout = side(
    group('ga', 'ta', [['ta', 'home']]),
    group('gb', 'tb', [
      ['tb', 'knowledge'],
      ['tc', 'apps'],
    ]),
  )
  await api(context, 'PUT', `${desk}/layout`, { version, layout })
  await page.goto(at('home'))
  await place(page, 'tb').waitFor()
  await nav(page, 'Apps').click()
  await place(page, 'tc').waitFor()
  await nav(page, 'Files & Docs').click()
  await place(page, 'tb').waitFor()
  await draft(page)
  await place(page, 'ta')
    .getByRole('heading', { name: /^Good .+, Owner$/ })
    .click()
  await page.waitForFunction(() => location.pathname === '/w/1/home')
  const where = () =>
    page.evaluate(() => ({
      path: location.pathname,
      entry: history.state.idx,
      focused: document.querySelector('.desk-pane[data-focused="true"]').dataset.place,
    }))
  for (let round = 0; round < 2; round++) {
    const before = await where()
    await page.goBack()
    await asking(page).waitFor()
    await page.waitForFunction((path) => location.pathname === path, before.path)
    assert.deepEqual(await where(), before)
    await asking(page).getByRole('button', { name: 'Keep editing' }).click()
    await asking(page).waitFor({ state: 'detached' })
    assert.equal(await draftText(page), 'unsaved draft')
  }
  await page.goBack()
  await asking(page)
    .getByRole('button', { name: /^Discard/ })
    .click()
  await place(page, 'tc').waitFor()
  await page.waitForFunction(() => location.pathname === '/w/1/apps')
})

scenario(
  'a change queued behind a conflict is not saved over the other browser’s layout while the pages are asked',
  async (s) => {
    const { page, context } = s
    await seed(
      s,
      alone(
        group('ga', 'ta', [
          ['ta', 'knowledge'],
          ['tb', 'home'],
          ['tc', 'boards'],
        ]),
      ),
    )
    await page.goto(at('knowledge'))
    await place(page, 'ta').waitFor()
    const { version } = await api(context, 'GET', desk)
    const winner = await api(context, 'PUT', `${desk}/layout`, {
      version,
      layout: alone(group('ga', 'tb', [['tb', 'home']])),
    })
    const seen = pause()
    const deliver = pause()
    await page.route(
      `**${desk}/layout`,
      async (route) => {
        const response = await route.fetch()
        assert.equal(response.status(), 409)
        seen.release()
        await deliver.wait
        await route.fulfill({ response })
      },
      { times: 1 },
    )
    await page.getByRole('button', { name: 'Close Home' }).click()
    await inTime(seen.wait, 'no save of the layout after “Close Home”')
    await draft(page)
    await page.getByRole('button', { name: 'Close Boards' }).click()
    deliver.release()
    await asking(page).waitFor()
    await new Promise((resolve) => setTimeout(resolve, 2000))
    assert.equal(await asking(page).count(), 1)
    assert.equal(await draftText(page), 'unsaved draft')
    assert.deepEqual(await api(context, 'GET', desk), winner)
  },
)

scenario('the newest layout is saved when the page is hidden while an older save is still on its way', async (s) => {
  const { page, context } = s
  await seed(s, alone(group('ga', 'ta', [['ta', 'home']])))
  await page.goto(at('home'))
  await place(page, 'ta').waitFor()
  const seen = pause()
  const deliver = pause()
  await page.route(
    `**${desk}/layout`,
    async (route) => {
      seen.release()
      await deliver.wait
      await route.fulfill({ response: await route.fetch() })
    },
    { times: 1 },
  )
  await newTab(page)
  await inTime(seen.wait, 'no save of the layout after a new tab')
  await newTab(page)
  const saved = answered(page, 200)
  await page.evaluate(() => window.dispatchEvent(new PageTransitionEvent('pagehide')))
  await saved
  deliver.release()
  for (let i = 0; i < 40; i++) {
    const saved = await api(context, 'GET', desk)
    if (JSON.stringify(saved.layout).split('"path"').length - 1 === 3) return
    await new Promise((resolve) => setTimeout(resolve, 250))
  }
  assert.fail('the third tab never reached the server')
})

async function overtakenSave(s) {
  const { page } = s
  await page.addInitScript(() => {
    const handled = []
    const json = Response.prototype.json
    Response.prototype.json = async function () {
      const body = await json.call(this)
      if (this.url.endsWith('/layout')) setTimeout(() => handled.push(this.status), 0)
      return body
    }
    window.handledSaves = handled
  })
  await seed(
    s,
    alone(
      group('ga', 'ta', [
        ['ta', 'knowledge'],
        ['tb', 'home'],
        ['tc', 'boards'],
      ]),
    ),
  )
  await page.goto(at('knowledge'))
  await place(page, 'ta').waitFor()
  const seen = pause()
  const accepted = pause()
  const refused = pause()
  const deliver = { 200: pause(), 409: pause() }
  let requests = 0
  await page.route(`**${desk}/layout`, async (route) => {
    requests += 1
    if (requests > 2) return route.continue()
    const older = requests === 1
    if (older) {
      seen.release()
      await accepted.wait
    }
    const response = await route.fetch()
    const status = older ? 409 : 200
    assert.equal(response.status(), status)
    ;(older ? refused : accepted).release()
    await deliver[status].wait
    await route.fulfill({ response })
  })
  await page.getByRole('button', { name: 'Close Home' }).click()
  await inTime(seen.wait, 'no save of the layout after “Close Home”')
  await draft(page)
  await page.getByRole('button', { name: 'Close Boards' }).click()
  await page.evaluate(() => window.dispatchEvent(new PageTransitionEvent('pagehide')))
  await inTime(refused.wait, 'the newer save and then the refusal of the older one did not both come')
  return async (status) => {
    deliver[status].release()
    await page.waitForFunction((expected) => window.handledSaves.includes(expected), status)
  }
}

async function nothingAsked({ page, context }) {
  await new Promise((resolve) => setTimeout(resolve, 2000))
  assert.equal(await asking(page).count(), 0)
  assert.equal(await draftText(page), 'unsaved draft')
  await savedTabs(context, 1)
  assert.equal(await asking(page).count(), 0)
  assert.equal(await draftText(page), 'unsaved draft')
}

scenario(
  'the refusal of an older save asks nothing while the save made when the page was hidden is still unanswered',
  async (s) => {
    const handle = await overtakenSave(s)
    await handle(409)
    assert.equal(await asking(s.page).count(), 0)
    await handle(200)
    await nothingAsked(s)
  },
)

scenario(
  'the refusal of an older save asks nothing after the save made when the page was hidden was answered',
  async (s) => {
    const handle = await overtakenSave(s)
    await handle(200)
    await handle(409)
    await nothingAsked(s)
  },
)

scenario('a reply of an older save that arrives after a newer one does not make the next save fail', async (s) => {
  const { page, context } = s
  await seed(s, alone(group('ga', 'ta', [['ta', 'home']])))
  await page.goto(at('home'))
  await place(page, 'ta').waitFor()
  const seen = pause()
  const deliver = pause()
  await page.route(
    `**${desk}/layout`,
    async (route) => {
      const response = await route.fetch()
      seen.release()
      await deliver.wait
      await route.fulfill({ response })
    },
    { times: 1 },
  )
  await newTab(page)
  await inTime(seen.wait, 'no save of the layout after a new tab')
  await newTab(page)
  const current = await api(context, 'GET', desk)
  const second = await api(context, 'PUT', `${desk}/layout`, { version: current.version, layout: current.layout })
  const refused = answered(page, 409)
  await page.evaluate(() => window.dispatchEvent(new PageTransitionEvent('pagehide')))
  await refused
  const older = answered(page, 200)
  deliver.release()
  const first = await (await older).json()
  assert.equal(second.version, first.version + 1)
  const next = answered(page, 200)
  await newTab(page)
  assert.equal((await next).request().postDataJSON().version, second.version)
  assert.equal(JSON.stringify((await api(context, 'GET', desk)).layout).split('"path"').length - 1, 4)
})

scenario('a conflict from the workspace that was left asks nothing in the one that was opened', async (s) => {
  const { page, context } = s
  await seed(
    s,
    alone(
      group('ga', 'ta', [
        ['ta', 'home'],
        ['tb', 'boards'],
      ]),
    ),
  )
  const created = await api(context, 'POST', '/api/workspaces', { name: 'Second workspace' })
  const other = created.workspace.id
  const { spaces } = await api(context, 'GET', `/api/workspaces/${other}/spaces`)
  const space = spaces.find((x) => x.kind === 'private')
  await api(context, 'PUT', `/api/workspaces/${other}/spaces/${space.id}/docs/draft.md`, { content: '# Saved\n' })
  await page.goto(at('home'))
  await place(page, 'ta').waitFor()
  const { version } = await api(context, 'GET', desk)
  const winner = await api(context, 'PUT', `${desk}/layout`, {
    version,
    layout: alone(group('ga', 'tb', [['tb', 'boards']])),
  })
  const seen = pause()
  const deliver = pause()
  await page.route(
    `**${desk}/layout`,
    async (route) => {
      const response = await route.fetch()
      assert.equal(response.status(), 409)
      seen.release()
      await deliver.wait
      await route.fulfill({ response })
    },
    { times: 1 },
  )
  await page.getByRole('button', { name: 'Close Boards' }).click()
  await inTime(seen.wait, 'no save of the layout after “Close Boards”')
  await page.getByRole('button', { name: 'Workspace' }).click()
  await page.getByText('Second workspace', { exact: true }).click()
  await page.waitForURL(`**/w/${other}/home`)
  await nav(page, 'Files & Docs').click()
  await page
    .getByRole('list', { name: 'Documents' })
    .getByRole('button', { name: /^draft\.md/ })
    .click()
  await page.getByRole('button', { name: 'Edit', exact: true }).click()
  await editor(page).fill('unsaved draft')
  deliver.release()
  await new Promise((resolve) => setTimeout(resolve, 1500))
  assert.equal(await asking(page).count(), 0)
  assert.equal(await draftText(page), 'unsaved draft')
  assert.deepEqual(await api(context, 'GET', desk), winner)
})

for (const [width, height] of [
  [390, 844],
  [820, 1180],
]) {
  scenario(
    `at ${width}px a page with one tab has no Tabs button, and the Desks entry of the account menu holds the desk switcher: it switches desks, makes one in a dialog that works, and keeps its focus rules`,
    async (s) => {
      const { page, context } = s
      await setUp(s)
      await page.setViewportSize({ width, height })
      const acme = await api(context, 'POST', '/api/workspaces/1/desks', {
        name: 'Acme',
        layout: { v: 1, focus: 'g', root: { group: 'g', active: 't', tabs: [{ id: 't', path: '/w/1/boards' }] } },
      })
      await page.goto('/w/1/home')
      await page.locator('.desk-pane').waitFor()
      assert.equal(await page.getByRole('button', { name: /^Tabs, \d+ open$/ }).count(), 0)
      await openDesksList(page)
      const list = page.getByRole('dialog', { name: 'Desktops' })
      const switcher = list.getByRole('button', { name: /^Desktop: / })
      assert.match(await switcher.textContent(), /Your main desktop/)
      await page.waitForFunction(
        ([w]) => {
          const r = [...document.querySelectorAll('[role="dialog"] button')]
            .find((b) => b.textContent?.includes('Your main desktop'))
            ?.getBoundingClientRect()
          return r !== undefined && r.left >= 0 && r.right <= w
        },
        [width],
      )

      await switcher.click()
      const menu = page.getByRole('menu', { name: 'Your desktops' })
      await menu.waitFor()
      await page.keyboard.press('Escape')
      await menu.waitFor({ state: 'detached' })
      await list.waitFor()
      await focusOn(switcher, 'the menu gave the focus back')

      await switcher.click()
      await page.getByRole('menuitem', { name: 'New empty desktop' }).click()
      const dialog = page.getByRole('dialog', { name: 'New desktop' })
      await dialog.waitFor()
      await dialog.getByRole('textbox', { name: 'Desktop name' }).fill('Launch')
      await page.keyboard.press('Tab')
      assert.equal(await dialog.evaluate((el) => el.contains(document.activeElement)), true, 'Tab stays in the dialog')
      const reply = await holdReply(page, 'POST', (url) => url.pathname === '/api/workspaces/1/desks')
      await dialog.getByRole('button', { name: 'Create' }).click()
      await list.waitFor({ state: 'detached' })
      await reply.waitForHeld()
      assert.equal(await dialog.isVisible(), true, 'the dialog stays until the server has made the desktop')
      reply.release()
      await dialog.waitFor({ state: 'detached' })
      assert.equal(await page.getByRole('button', { name: /^Tabs, \d+ open$/ }).count(), 0)
      const { desks } = await api(context, 'GET', '/api/workspaces/1/desks')
      assert.deepEqual(
        desks.map((d) => d.name),
        ['', 'Acme', 'Launch'],
      )

      await openDesksList(page)
      await list.getByRole('button', { name: /^Desktop: Launch/ }).click()
      await page.getByRole('menuitemradio', { name: 'Acme' }).click()
      await list.waitFor({ state: 'detached' })
      await page.waitForURL(/\/w\/1\/boards/)
      assert.equal(await page.evaluate(() => localStorage.getItem(`taskto:desk:1:1`)), String(acme.id))
    },
  )
}

for (const [width, height] of [
  [390, 844],
  [820, 1180],
]) {
  scenario(
    `at ${width}px the Tabs button appears with the second tab, and the Desks entry then opens the Tabs list`,
    async (s) => {
      const { page, context } = s
      await setUp(s)
      await page.setViewportSize({ width, height })
      await page.goto('/w/1/home')
      await page.locator('.desk-pane').waitFor()
      assert.equal(await page.getByRole('button', { name: /^Tabs, \d+ open$/ }).count(), 0)
      const desk = await api(context, 'GET', '/api/workspaces/1/desks/main')
      await api(context, 'PUT', '/api/workspaces/1/desks/main/layout', {
        version: desk.version,
        layout: {
          v: 1,
          focus: 'g',
          root: {
            group: 'g',
            active: 'a',
            tabs: [
              { id: 'a', path: '/w/1/home' },
              { id: 'b', path: '/w/1/boards' },
            ],
          },
        },
      })
      await page.reload()
      const button = page.getByRole('button', { name: 'Tabs, 2 open' })
      await button.waitFor()
      const box = await button.boundingBox()
      assert.ok(box.x >= 0 && box.x + box.width <= width, `the button is inside the ${width}px screen`)
      await button.click()
      const list = page.getByRole('dialog', { name: 'Tabs' })
      await list.waitFor()
      await page.keyboard.press('Escape')
      await list.waitFor({ state: 'detached' })
      await focusOn(button, 'the button has the focus back')
      await openDesksList(page, 'Tabs')
      assert.equal(await list.getByRole('button', { name: /^Desktop: / }).count(), 1)
      assert.equal(await list.getByRole('button', { name: 'Boards', exact: true }).count(), 1)
    },
  )
}

const longName = 'W'.repeat(60)

for (const [width, height] of [
  [320, 640],
  [390, 844],
  [1280, 900],
]) {
  for (const direction of ['ltr', 'rtl']) {
    scenario(
      `at ${width}px, ${direction}, with a 20px root font, a 60-character desk name stays inside the switcher’s trigger and the page`,
      async (s) => {
        const { page, context } = s
        await setUp(s)
        const long = await api(context, 'POST', '/api/workspaces/1/desks', { name: longName })
        await page.setViewportSize({ width, height })
        await page.goto(`/w/1/home?desk=${long.id}`)
        await page.addStyleTag({ content: 'html { font-size: 20px; }' })
        await page.evaluate((dir) => {
          document.documentElement.dir = dir
        }, direction)
        if (width < 1280) await openDesksList(page)
        const trigger = page.getByRole('button', { name: new RegExp(`^Desktop: ${longName}`) })
        await trigger.waitFor()
        await page.waitForFunction(() => document.getAnimations().length === 0)
        const box = await trigger.evaluate((el) => {
          const r = el.getBoundingClientRect()
          const icon = el.querySelector('svg:not(.desk-menu-mark)')?.getBoundingClientRect()
          return {
            left: r.left,
            right: r.right,
            iconLeft: icon?.left,
            iconRight: icon?.right,
            overflow: document.documentElement.scrollWidth - document.documentElement.clientWidth,
            text: el.textContent,
          }
        })
        assert.ok(box.left >= 0 && box.right <= width, `the trigger lies in the viewport: ${JSON.stringify(box)}`)
        assert.ok(box.iconRight > box.iconLeft, 'the desktop indicator has a visible width')
        assert.ok(box.iconLeft >= 0 && box.iconRight <= width, `the indicator is visible: ${JSON.stringify(box)}`)
        assert.ok(box.iconLeft >= box.left && box.iconRight <= box.right, 'the indicator is inside the trigger')
        assert.ok(box.overflow <= 0, `the page does not scroll sideways: ${JSON.stringify(box)}`)
        assert.ok(box.text.includes(longName), 'the whole name stays in the accessible text')
      },
    )
  }
}

scenario('a bar between two panes is on the edge between them and a drag or an arrow resizes them', async (s) => {
  const { page, context } = s
  await setUp(s)
  await page.goto('/w/1/home')
  await deskReady(page)
  await splitFromMenu(page)
  await page.waitForFunction(() => document.querySelectorAll('.desk-pane').length === 2)
  const widths = () =>
    page.evaluate(() => [...document.querySelectorAll('.desk-pane')].map((p) => p.getBoundingClientRect().width))
  const bar = page.getByRole('separator')
  const [before] = await widths()
  const edge = await page.evaluate(() => document.querySelectorAll('.desk-pane')[1].getBoundingClientRect().left)
  const at = await bar.boundingBox()
  assert.ok(Math.abs(at.x - edge) <= 2, `the bar is at ${at.x}, the second pane starts at ${edge}`)
  assert.ok(at.height > 100, `the bar is ${at.height} high`)
  const beside = await page.evaluate(({ x, y }) => document.elementFromPoint(x, y)?.closest('.desk-resizer') != null, {
    x: at.x + at.width / 2 + 6,
    y: at.y + at.height / 2,
  })
  assert.ok(beside, 'a press 6 px beside the line reaches the bar, not the pane')

  await bar.focus()
  await page.keyboard.press('ArrowRight')
  const [afterKey] = await widths()
  assert.ok(afterKey > before + 20, `an arrow moved the edge from ${before} to ${afterKey}`)

  const moved = await bar.boundingBox()
  await page.mouse.move(moved.x + moved.width / 2, moved.y + moved.height / 2)
  await page.mouse.down()
  await page.mouse.move(moved.x - 150, moved.y + moved.height / 2, { steps: 5 })
  await page.mouse.up()
  const [afterDrag] = await widths()
  assert.ok(afterDrag < afterKey - 100, `a drag moved the edge from ${afterKey} to ${afterDrag}`)

  for (let i = 0; i < 40; i++) {
    const { layout } = await api(context, 'GET', '/api/workspaces/1/desks/main')
    const first = layout?.root?.sizes?.[0]
    if (first !== undefined && Math.abs(first - afterDrag / (await widths()).reduce((a, b) => a + b, 0)) < 0.02) return
    await new Promise((resolve) => setTimeout(resolve, 250))
  }
  assert.fail('the new sizes were never saved')
})

scenario('a tab’s name is read only once its page has reported its title', async (s) => {
  const { page } = s
  await seed(
    s,
    alone(
      group('ga', 'ta', [
        ['ta', 'boards'],
        ['tb', 'knowledge'],
      ]),
    ),
  )
  const held = pause()
  await page.route('**/api/workspaces/1/spaces/*/boards', async (route) => {
    await held.wait
    await route.continue()
  })
  await page.goto(at('boards'))
  await place(page, 'ta').waitFor()
  assert.deepEqual(await tabNames(page), ['Boards', 'Files & Docs'])
  let answered = false
  const names = tabsAre(page, ['Personal', 'Files & Docs']).then((seen) => {
    answered = true
    return seen
  })
  await page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))))
  assert.equal(answered, false)
  assert.deepEqual(await tabNames(page), ['Boards', 'Files & Docs'])
  held.release()
  assert.deepEqual(await names, ['Personal', 'Files & Docs'])
})

for (const [width, height, touch] of [
  [1440, 900, false],
  [390, 844, true],
]) {
  scenario(
    `at ${width}x${height} with one tab the page starts at the top of the window, with no desk row or tab strip above it`,
    async (s) => {
      const { page } = s
      await setUp(s)
      await page.goto('/w/1/home')
      await deskReady(page)
      const heading = page.getByRole('main').getByRole('heading', { level: 1 }).first()
      await heading.waitFor()
      assert.equal(await page.locator('.desk-bar').count(), 0)
      assert.equal(await page.getByRole('tablist').count(), 0)
      const geometry = await page.evaluate(() => {
        const rect = (el) => el.getBoundingClientRect()
        const pane = document.querySelector('.desk-pane')
        const panel = pane.querySelector('.desk-panel')
        const main = document.querySelector('main')
        const title = main.querySelector('h1')
        return {
          paneBelowMain: rect(pane).top - rect(main).top,
          panelBelowPane: rect(panel).top - rect(pane).top,
          titleBelowPanel: rect(title).top - rect(panel).top,
        }
      })
      assert.ok(geometry.paneBelowMain <= 1, `the pane starts ${geometry.paneBelowMain} px below the main area`)
      assert.ok(geometry.panelBelowPane <= 1, `the page starts ${geometry.panelBelowPane} px below its pane`)
      assert.ok(geometry.titleBelowPanel < 80, `the title is ${geometry.titleBelowPanel} px below the page's top`)
    },
    { viewport: { width, height }, touch },
  )
}

scenario('another device can reopen a named desk’s saved Files & Docs folder and see its color', async (s) => {
  const { page, context, browser, base } = s
  await setUp(s)
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const space = spaces.find((candidate) => candidate.kind === 'private')
  await api(context, 'PUT', `/api/workspaces/1/spaces/${space.id}/docs/plans/brief.md`, { content: '# Launch brief' })
  const switcher = (p) => p.locator(DESK_SWITCHER).first()
  const organize = async (p) => {
    await switcher(p).click()
    await p.getByRole('menuitem', { name: 'Desktop contents and color' }).click()
    return p.getByRole('dialog', { name: 'Desktop contents and color' })
  }
  await page.goto('/w/1/knowledge')
  await deskReady(page)
  await switcher(page).click()
  await page.getByRole('menuitem', { name: 'Save this layout as a new desktop' }).click()
  await page.getByRole('textbox', { name: 'Desktop name' }).fill('Launch')
  await page.getByRole('button', { name: 'Create', exact: true }).click()
  await switcher(page).getByText('Launch').waitFor()
  await page.getByRole('button', { name: 'Actions for plans' }).click()
  await page.getByRole('menuitem', { name: 'Save folder to this desktop' }).click()
  await page.getByRole('region', { name: 'Notifications' }).getByText('Folder saved to this desktop').waitFor()
  const first = await organize(page)
  const saved = page.waitForResponse((r) => r.url().endsWith('/items') && r.request().method() === 'POST')
  await first.getByRole('combobox', { name: 'Desktop color' }).selectOption('green')
  assert.equal((await saved).status(), 204)
  const next = await browser.newContext({
    baseURL: base,
    storageState: { cookies: await context.cookies(), origins: [] },
  })
  const second = await next.newPage()
  await second.goto('/w/1/home')
  await deskReady(second)
  await switcher(second).click()
  await second.getByRole('menuitemradio', { name: /Launch/ }).click()
  await switcher(second).getByText('Launch').waitFor()
  const dialog = await organize(second)
  assert.equal(await dialog.getByRole('combobox', { name: 'Desktop color' }).inputValue(), 'green')
  await dialog.getByRole('button', { name: 'plans', exact: true }).click()
  await second.getByRole('button', { name: /^brief\.md/ }).click()
  await second.getByRole('heading', { name: 'Launch brief', exact: true }).waitFor()
  await next.close()
})
