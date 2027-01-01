import assert from 'node:assert/strict'
import { api, focusOn, installExpenseTracker, owner, scenario, setUp } from '../support.mjs'

scenario(
  'in the rail every sidebar link and button has its name, the pinned apps too',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    await installExpenseTracker(s)
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((x) => x.kind === 'private')
    const { apps } = await api(context, 'GET', `/api/workspaces/1/spaces/${space.id}/apps`)
    await api(context, 'POST', '/api/workspaces/1/home/items', { kind: 'pin', space_id: space.id, app_id: apps[0].id })
    await page.goto('/w/1/home')

    const nav = page.getByRole('navigation', { name: 'Sections' })
    await nav.getByRole('region', { name: 'Pinned apps' }).waitFor()
    const label = nav.locator('.ui-shell-link-label').first()
    assert.ok((await label.boundingBox()).width <= 1, 'the rail shows icons, not labels')

    const tree = await nav.ariaSnapshot()
    const links = tree.split('\n').filter((line) => /^\s*- link\b/.test(line))
    assert.ok(links.length >= 8, `the sections, the inbox, Settings and the pin: ${tree}`)
    for (const line of links) assert.match(line, /- link "[^"]+"/, `a link with no name: ${line}`)
    for (const name of ['Home', 'Conversations', 'Files & Docs', 'Boards', 'Apps', 'Notifications', 'Settings']) {
      assert.equal(await nav.getByRole('link', { name, exact: true }).count(), 1, name)
    }
    const pin = nav.getByRole('region', { name: 'Pinned apps' }).getByRole('link')
    assert.equal(await pin.count(), 1)
    assert.ok(await pin.locator('.ui-avatar').isVisible(), 'the pin keeps its app avatar in the rail')

    const exact = true
    assert.equal(await page.getByRole('button', { name: `Workspace: ${owner.workspace}`, exact }).count(), 1)
    assert.equal(await page.getByRole('button', { name: `Account: ${owner.name} ${owner.email}`, exact }).count(), 1)
  },
  { viewport: { width: 820, height: 1100 } },
)

scenario(
  'on a touch tablet one tap on the rail menu shows every destination with its text, and choosing one closes it',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    await installExpenseTracker(s)
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((x) => x.kind === 'private')
    const { apps } = await api(context, 'GET', `/api/workspaces/1/spaces/${space.id}/apps`)
    await api(context, 'POST', '/api/workspaces/1/home/items', { kind: 'pin', space_id: space.id, app_id: apps[0].id })
    await page.route('**/approval-count', (r) => r.fulfill({ json: { count: 2 } }))
    await page.goto('/w/1/home')
    assert.ok(await page.evaluate(() => matchMedia('(pointer: coarse)').matches), 'the touch controls are used')

    const nav = page.getByRole('navigation', { name: 'Sections' })
    await nav.getByRole('region', { name: 'Pinned apps' }).waitFor()
    const railWidth = (await page.locator('.ui-shell-sidebar').boundingBox()).width
    assert.ok(railWidth < 80, `the rail is ${railWidth}px wide`)
    const search = page.locator('.ui-shell-search')
    assert.equal(await search.evaluate((el) => getComputedStyle(el).borderTopColor), 'rgba(0, 0, 0, 0)')

    const menu = page.getByRole('button', { name: 'Open the menu' })
    await menu.tap()
    await page.getByRole('button', { name: 'Close the menu' }).waitFor()
    await page.waitForFunction(() => document.querySelector('.ui-shell-sidebar').getBoundingClientRect().width > 200)
    const names = await nav
      .locator('.ui-shell-link-label')
      .evaluateAll((all) => all.filter((el) => el.getBoundingClientRect().width > 1).map((el) => el.textContent.trim()))
    for (const name of ['Home', 'Conversations', 'Files & Docs', 'Boards', 'Apps', 'Notifications', 'Settings']) {
      assert.ok(names.includes(name), `${name} is readable: ${names}`)
    }
    const pin = await nav.getByRole('region', { name: 'Pinned apps' }).locator('.ui-shell-link-label').textContent()
    assert.ok(pin.length > 2, `the pinned app is named in full: ${pin}`)
    assert.equal(
      await page.locator('.ui-shell-count').filter({ hasText: '2' }).count(),
      1,
      'the request count is shown',
    )
    assert.equal(await page.getByRole('main').evaluate((el) => el.inert), true, 'the page behind is inert')

    await nav.getByRole('link', { name: 'Boards', exact: true }).tap()
    await page.waitForURL('**/boards')
    await page.waitForFunction(() => document.querySelector('.ui-shell-sidebar').getBoundingClientRect().width < 80)
    await page.getByRole('button', { name: 'Open the menu' }).waitFor()

    await page.getByRole('button', { name: 'Open the menu' }).tap()
    await page.getByRole('button', { name: 'Close the menu' }).waitFor()
    await page.keyboard.press('Escape')
    await page.getByRole('button', { name: 'Open the menu' }).waitFor()
    await focusOn(page.getByRole('button', { name: 'Open the menu' }))
  },
  { viewport: { width: 820, height: 1100 }, touch: true, contextOptions: { isMobile: true } },
)

scenario('the page has the full phone width at 768px and shares it with the rail at 769px', async (s) => {
  const { page } = s
  await setUp(s)
  const main = page.getByRole('main')
  const railMenu = page.locator('.ui-shell-rail-menu')
  const bar = page.locator('.ui-shell-bar')
  await page.setViewportSize({ width: 769, height: 900 })
  await railMenu.waitFor()
  assert.equal(await bar.isVisible(), false)
  const rail = await page.locator('.ui-shell-sidebar').boundingBox()
  assert.ok(rail.width > 0 && rail.width < 80)
  assert.equal((await main.boundingBox()).width, 769 - rail.width)

  await page.setViewportSize({ width: 768, height: 900 })
  await bar.waitFor()
  await railMenu.waitFor({ state: 'detached' })
  assert.equal((await main.boundingBox()).width, 768)
  await bar.getByRole('button', { name: 'Open the menu' }).click()
  await page.getByRole('navigation', { name: 'Sections' }).waitFor()
  assert.equal(await page.getByRole('button', { name: 'Close the menu' }).count(), 1)
})

scenario(
  'the desktop sidebar collapses to a rail by keyboard, the page takes its width and keeps its text, also after a reload',
  async (s) => {
    const { page } = s
    await setUp(s)
    await page.goto('/w/1/settings/skills')
    await page.getByRole('button', { name: 'New skill' }).first().waitFor()
    const sidebar = page.locator('.ui-shell-sidebar')
    const main = page.getByRole('main')
    const widths = async () => ({
      sidebar: (await sidebar.boundingBox()).width,
      main: (await main.boundingBox()).width,
    })
    const full = await widths()
    const node = await main.elementHandle()
    const search = page.getByRole('searchbox').first()
    await search.fill('token')

    const collapse = page.getByRole('button', { name: 'Collapse the sidebar' })
    const expand = page.getByRole('button', { name: 'Expand the sidebar' })
    await sidebar.locator('.ui-shell-switcher-button').focus()
    await page.keyboard.press('Shift+Tab')
    await focusOn(collapse)
    await sidebar.locator('.ui-shell-head .ui-tooltip[data-open]').waitFor()
    await page.keyboard.press('Enter')
    await expand.waitFor()
    await focusOn(expand)
    const compact = await widths()
    assert.ok(compact.sidebar < 80, `the rail is ${compact.sidebar}px wide`)
    assert.equal(Math.round(compact.main - full.main), Math.round(full.sidebar - compact.sidebar))
    assert.ok(compact.main - full.main > 150, `the page grew by ${compact.main - full.main}px`)
    assert.equal(await search.inputValue(), 'token')
    assert.equal(await node.evaluate((el) => el.isConnected), true, 'the page is the node that was there')
    assert.equal(await sidebar.evaluate((el) => el.scrollWidth - el.clientWidth), 0)

    const centres = await sidebar
      .locator(
        '.ui-shell-collapse svg, .ui-shell-search svg, .ui-shell-link > svg, .ui-shell-desk-slot .desk-menu-mark',
      )
      .evaluateAll((nodes) =>
        nodes.map((el) => {
          const { x, width } = el.getBoundingClientRect()
          return x + width / 2
        }),
      )
    assert.ok(Math.max(...centres) - Math.min(...centres) < 1.5, centres.join(', '))
    const mark = await sidebar.locator('.ui-shell-logo').boundingBox()
    assert.ok(mark.width >= 24 && mark.height >= 24, `the logo's mark is whole: ${mark.width}x${mark.height}`)

    await sidebar.locator('.ui-shell-desk-slot button').click()
    await page.getByRole('menu').waitFor()
    await page.keyboard.press('Escape')
    await sidebar.locator('.ui-shell-search').click()
    await page.getByRole('dialog').waitFor()
    await page.keyboard.press('Escape')
    await page.getByRole('dialog').waitFor({ state: 'detached' })

    await page.reload()
    await expand.waitFor()
    assert.equal((await sidebar.boundingBox()).width, compact.sidebar)

    await page.setViewportSize({ width: 820, height: 900 })
    await page.getByRole('button', { name: 'Open the menu' }).click()
    await page.waitForFunction(() => document.querySelector('.ui-shell-sidebar').getBoundingClientRect().width > 200)
    assert.equal(await expand.count(), 0, 'the tablet keeps its own menu button')
    await page.keyboard.press('Escape')
    await page.setViewportSize({ width: 390, height: 844 })
    await page.locator('.ui-shell-bar').waitFor()
    assert.equal(await page.locator('.ui-shell').getAttribute('data-sidebar'), 'full')
    assert.equal(await expand.count(), 0, 'the phone keeps its drawer')
    await page.setViewportSize({ width: 1280, height: 900 })

    await expand.focus()
    await page.keyboard.press('Space')
    await focusOn(collapse)
    assert.deepEqual(await widths(), full)
  },
)

scenario(
  'on a phone, a link in the menu takes the keyboard to the new page; Settings says its name above the tab',
  async (s) => {
    const { page } = s
    await setUp(s)
    await page.setViewportSize({ width: 390, height: 844 })
    await page.goto('/w/1/home')
    await page.getByRole('heading', { level: 1 }).first().waitFor()
    for (const name of ['Boards', 'Settings']) {
      await page.getByRole('button', { name: 'Open the menu' }).click()
      await page.getByRole('navigation', { name: 'Sections' }).getByRole('link', { name, exact: true }).click()
      await page.waitForFunction(() => document.activeElement?.tagName === 'MAIN', null, { timeout: 5_000 })
    }
    const main = page.getByRole('main')
    await main.locator('.settings-path').waitFor()
    assert.equal((await main.locator('.settings-path').textContent()).trim(), 'Settings')
    await page.setViewportSize({ width: 1440, height: 900 })
    assert.equal(await main.locator('.settings-path').isVisible(), false)
  },
)

scenario(
  'pine navigation keeps its contrast, aligned controls and reachable account on short screens',
  async (s) => {
    const { page } = s
    await setUp(s)
    const sidebar = page.locator('.ui-shell-sidebar')
    const account = sidebar.locator('.ui-shell-account-button')
    const pine = 'rgb(18, 46, 39)'
    const mint = 'rgb(121, 237, 184)'
    const light = 'rgb(213, 230, 222)'
    const background = (locator) => locator.evaluate((el) => getComputedStyle(el).backgroundColor)
    const text = (locator) => locator.evaluate((el) => getComputedStyle(el).color)

    for (const [width, height] of [
      [1280, 720],
      [844, 390],
      [320, 568],
    ]) {
      await page.setViewportSize({ width, height })
      await page.goto('/w/1/home')
      const menu = page.getByRole('button', { name: 'Open the menu' })
      if (width === 320) {
        await page.evaluate(() => document.documentElement.setAttribute('dir', 'rtl'))
        assert.equal(await background(page.locator('.ui-shell-bar')), pine)
        assert.equal(await text(menu), light)
        await menu.tap()
      }
      if (width === 844) {
        await menu.waitFor()
        const icons = sidebar.locator('.ui-shell-rail-menu svg, .ui-shell-search svg, .ui-shell-link > svg')
        const centres = await icons.evaluateAll((nodes) =>
          nodes.map((node) => {
            const { x, width } = node.getBoundingClientRect()
            return x + width / 2
          }),
        )
        assert.ok(centres.length > 2 && Math.max(...centres) - Math.min(...centres) < 1, centres.join(', '))
      }
      if (width === 1280) {
        assert.equal(await text(sidebar.locator('.ui-shell-desk-slot button[aria-haspopup="menu"]:enabled')), light)
      }
      assert.equal(await background(sidebar), pine)
      assert.equal(await text(sidebar.locator('[aria-current="page"]')), mint)
      assert.equal(await text(sidebar.locator('.ui-shell-search')), light)
      const small = await page
        .locator('.ui-shell-sidebar :is(a,button):visible, .ui-shell-bar button:visible')
        .evaluateAll((controls) =>
          controls.filter((el) => el.offsetWidth < 44 || el.offsetHeight < 44).map((el) => el.className),
        )
      assert.deepEqual(small, [], `touch targets at ${width}px`)
      await account.focus()
      const box = await account.boundingBox()
      assert.ok(box.y >= 0 && box.y + box.height <= height, 'account scrolls into view')
      assert.equal(await sidebar.evaluate((el) => el.scrollWidth - el.clientWidth), 0)
      await page.keyboard.press('Enter')
      const list = page.getByRole('menu')
      await list.waitFor()
      assert.equal(await text(list), await text(page.locator('body')), 'the menu uses the page theme')
      if (width === 1280) {
        await list.getByRole('menuitemradio', { name: 'Dark' }).click()
        await page.waitForFunction(() => document.documentElement.dataset.theme === 'dark')
        assert.equal(await background(sidebar), pine)
      } else {
        await page.keyboard.press('Escape')
      }
      await list.waitFor({ state: 'hidden' })
      if (width === 320) {
        await page.keyboard.press('Escape')
        await focusOn(menu)
      }
    }
  },
  { touch: true, contextOptions: { reducedMotion: 'reduce' } },
)

const LONG = 'Northwind'.repeat(9)

async function menuFacts(page) {
  const switcher = page.getByRole('button', { name: /^Workspace: / })
  await switcher.focus()
  await page.keyboard.press('Enter')
  const menu = page.getByRole('menu')
  await menu.waitFor()
  return menu.evaluate((list) => {
    const box = list.getBoundingClientRect()
    const checked = list.querySelector('[aria-checked="true"]')
    const check = checked.querySelector('.ui-menu-item-check')
    const c = check.getBoundingClientRect()
    const long = [...list.querySelectorAll('[role="menuitemradio"]')].find((i) => i.textContent.length > 50)
    const label = long.querySelector('.ui-menu-item-label').getBoundingClientRect()
    const item = long.getBoundingClientRect()
    const group = list.querySelector('.ui-menu-group')
    return {
      groupGap: group ? getComputedStyle(group).rowGap : null,
      sideways: list.scrollWidth - list.clientWidth,
      checkInside: c.left >= box.left && c.right <= box.right,
      wrapped: label.height > parseFloat(getComputedStyle(long).lineHeight) * 1.5,
      roomAbove: label.top - item.top,
      roomBelow: item.bottom - label.bottom,
    }
  })
}

async function checkMark(page, colorScheme) {
  await page.emulateMedia({ colorScheme })
  return page.getByRole('menu').evaluate((list) => {
    const role = (name) => {
      const sample = list.appendChild(document.createElement('span'))
      sample.style.color = `var(${name})`
      const { color } = getComputedStyle(sample)
      sample.remove()
      return color
    }
    const luminance = (color) => {
      const [r, g, b] = color.match(/[\d.]+/g).map((v) => {
        const c = Number(v) / 255
        return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4
      })
      return 0.2126 * r + 0.7152 * g + 0.0722 * b
    }
    const color = getComputedStyle(list.querySelector('[aria-checked="true"] .ui-menu-item-check')).color
    const ground = getComputedStyle(list).backgroundColor
    const [light, dark] = [luminance(color), luminance(ground)].sort((a, b) => b - a)
    return {
      color,
      ground,
      accent: role('--color-accent-edge'),
      muted: role('--color-text-muted'),
      contrast: (light + 0.05) / (dark + 0.05),
    }
  })
}

for (const width of [390, 1440]) {
  scenario(
    `at ${width}px a long workspace name wraps inside the switcher's menu, and the check marks stay in sight`,
    async (s) => {
      const { page, context } = s
      const SIZE = { width, height: 900 }
      await setUp(s)
      await page.setViewportSize(SIZE)
      await api(context, 'POST', '/api/workspaces', { name: LONG })
      await page.goto('/w/1/conversations')
      if (width < 768) await page.getByRole('button', { name: 'Open the menu' }).click()
      const facts = await menuFacts(page)
      assert.equal(facts.sideways, 0, 'the menu does not scroll sideways')
      assert.ok(facts.checkInside, 'the check mark is inside the menu')
      for (const colorScheme of ['light', 'dark']) {
        const mark = await checkMark(page, colorScheme)
        assert.match(mark.ground, /^rgb\(/, 'the menu has a solid ground')
        assert.equal(mark.color, mark.accent, `the check mark has the selection's colour, ${colorScheme}`)
        assert.notEqual(mark.color, mark.muted, `the check mark has the icons' muted colour, ${colorScheme}`)
        assert.ok(mark.contrast >= 3, `the check mark's contrast is ${mark.contrast}, ${colorScheme}`)
      }
      assert.ok(facts.wrapped, 'the long name wraps')
      assert.equal(facts.groupGap, '1px', 'the gap between grouped items is the thin line')
      assert.ok(facts.roomAbove >= 7 && facts.roomBelow >= 7, `room around a wrapped item: ${JSON.stringify(facts)}`)
    },
  )
}

scenario(
  'in the rail nothing overflows sideways, the count sits on the bell’s corner, and the switcher has a hover ground',
  async (s) => {
    const { page } = s
    const SIZE = { width: 820, height: 1100 }
    await setUp(s)
    await page.setViewportSize(SIZE)
    await page.route('**/notifications/count', (r) => r.fulfill({ json: { unread: 150 } }))
    await page.goto('/w/1/conversations')
    const nav = page.getByRole('navigation', { name: 'Sections' })
    const notifications = nav.getByRole('link', { name: 'Notifications, 150 unread in this workspace' })
    const count = notifications.locator('.ui-shell-count')
    await count.waitFor()
    assert.equal(await count.textContent(), '99+')
    const facts = await count.evaluate((badge) => {
      const sidebar = badge.closest('.ui-shell-sidebar')
      const pill = badge.getBoundingClientRect()
      const bell = badge.parentElement.querySelector('svg').getBoundingClientRect()
      return {
        overflow: sidebar.scrollWidth - sidebar.clientWidth,
        overTop: Math.max(0, pill.bottom - bell.top),
        visibleBell: bell.width > 0 && bell.height > 0,
      }
    })
    assert.equal(facts.overflow, 0, 'the rail does not overflow sideways')
    assert.ok(facts.visibleBell, 'the notification bell has a visible box')
    assert.ok(facts.overTop <= 4, `the count covers ${facts.overTop}px of the bell`)
    const switcher = page.getByRole('button', { name: /^Workspace: / })
    await switcher.hover()
    await page.waitForTimeout(200)
    const ground = await switcher.evaluate((b) => getComputedStyle(b).backgroundColor)
    assert.notEqual(ground, 'rgba(0, 0, 0, 0)', 'a hovered switcher has a ground')
  },
)

for (const locale of ['en', 'pt-BR']) {
  scenario(`no sidebar label is cut beside a two-digit badge, current or not, ${locale}`, async (s) => {
    const { page } = s
    await setUp(s)
    await page.evaluate((lang) => localStorage.setItem('taskto.locale', lang), locale)
    await page.route('**/approval-count', (r) => r.fulfill({ json: { count: 88 } }))
    const facts = () =>
      page.evaluate(() => {
        const link = document.querySelector('.ui-shell-nav-end .ui-shell-link:has(.ui-shell-count)')
        const label = link.querySelector('.ui-shell-link-label')
        const badge = link.querySelector('.ui-shell-count').getBoundingClientRect()
        const box = label.getBoundingClientRect()
        const cut = [...document.querySelectorAll('.ui-shell-nav .ui-shell-link-label')].filter(
          (el) => el.scrollWidth > el.clientWidth || el.scrollHeight > el.clientHeight,
        )
        return {
          current: link.getAttribute('aria-current') === 'page',
          weight: getComputedStyle(label).fontWeight,
          text: label.textContent,
          lines: Math.round(box.height / parseFloat(getComputedStyle(label).lineHeight)),
          clear: box.right <= badge.left || box.left >= badge.right,
          overflow: link.scrollWidth - link.clientWidth,
          cut: cut.map((el) => el.textContent),
        }
      })
    await page.goto('/w/1/home')
    await page.locator('.ui-shell-nav-end .ui-shell-count').waitFor()
    const rest = await facts()
    await page.goto('/w/1/admin')
    await page.locator('.ui-shell-nav-end .ui-shell-link[aria-current="page"] .ui-shell-count').waitFor()
    const current = await facts()
    assert.equal(rest.current, false)
    assert.equal(current.current, true)
    assert.equal(current.weight, rest.weight, 'the current item keeps the label’s weight')
    assert.equal(current.lines, rest.lines, 'the current item keeps the label’s lines')
    for (const f of [rest, current]) {
      assert.deepEqual(f.cut, [], `labels cut: ${f.cut}`)
      assert.ok(f.clear, `the label of ${f.text} is clear of its badge`)
      assert.equal(f.overflow, 0, 'the link does not overflow')
    }
  })
}

scenario(
  'in the rail the current item keeps the weight of the others',
  async (s) => {
    const { page } = s
    await setUp(s)
    await page.route('**/approval-count', (r) => r.fulfill({ json: { count: 88 } }))
    await page.goto('/w/1/admin')
    const links = page.getByRole('navigation', { name: 'Sections' }).locator('.ui-shell-link')
    await links.first().waitFor()
    const weights = await links.evaluateAll((all) => [
      ...new Set(all.map((el) => getComputedStyle(el.querySelector('.ui-shell-link-label')).fontWeight)),
    ])
    assert.equal(weights.length, 1, `one weight in the rail: ${weights}`)
  },
  { viewport: { width: 820, height: 1100 } },
)

for (const width of [390, 820]) {
  scenario(
    `at ${width}px, with a 20px root font, the box cut to the logo's mark is as wide as the mark is high`,
    async (s) => {
      const { page } = s
      const SIZE = { width, height: 900 }
      await setUp(s)
      await page.setViewportSize(SIZE)
      await page.goto('/w/1/conversations')
      await page.locator('.ui-shell').waitFor()
      await page.evaluate(() => document.documentElement.style.setProperty('font-size', '20px'))
      const { box, mark } = await page.evaluate(() => {
        const cut = document.querySelector(window.innerWidth <= 768 ? '.ui-shell-bar-mark' : '.ui-shell-logo')
        return { box: cut.getBoundingClientRect().width, mark: cut.querySelector('svg').getBoundingClientRect().height }
      })
      assert.ok(Math.abs(box - mark) < 0.5, `the box is ${box}px for a mark ${mark}px high`)
    },
  )
}

for (const dir of ['ltr', 'rtl']) {
  scenario(`at 320px (${dir}) the switcher's tooltip is never drawn over the switcher`, async (s) => {
    const { page, context } = s
    const SIZE = { width: 320, height: 800 }
    await setUp(s)
    await page.setViewportSize(SIZE)
    const made = await api(context, 'POST', '/api/workspaces', { name: 'Northwind Studio Design' })
    await page.goto(`/w/${made.workspace.id}/conversations`)
    await page.locator('.ui-shell').waitFor()
    await page.evaluate((d) => document.documentElement.setAttribute('dir', d), dir)
    await page.getByRole('button', { name: 'Open the menu' }).click()
    await page.waitForTimeout(500)
    await page.getByRole('button', { name: /^Workspace: / }).focus()
    await page.keyboard.press('Shift+Tab')
    await page.keyboard.press('Tab')
    const tip = page.locator('.ui-shell-switcher [role="tooltip"][data-open]')
    await tip.waitFor()
    const over = await page.evaluate(() => {
      const b = document.querySelector('.ui-shell-switcher-button').getBoundingClientRect()
      const r = document.querySelector('.ui-shell-switcher [role="tooltip"]').getBoundingClientRect()
      return !(r.bottom <= b.top || r.top >= b.bottom || r.right <= b.left || r.left >= b.right)
    })
    assert.equal(over, false, 'the tooltip is beside, above or below the switcher, not over it')
  })
}

const SAVED_DESK = {
  v: 1,
  focus: 'ga',
  root: {
    split: 'row',
    sizes: [0.6, 0.4],
    children: [
      {
        group: 'ga',
        active: 'ta',
        tabs: [
          { id: 'ta', path: '/w/1/home' },
          { id: 'tb', path: '/w/1/knowledge' },
        ],
      },
      { group: 'gb', active: 'tc', tabs: [{ id: 'tc', path: '/w/1/boards' }] },
    ],
  },
}

for (const [where, width] of [
  ['phone', 320],
  ['phone', 390],
  ['tablet', 820],
]) {
  scenario(`at ${width}px (${where}) the Tabs button has a name and opens the list of every tab`, async (s) => {
    const { page, context } = s
    await setUp(s)
    const desk = await api(context, 'GET', '/api/workspaces/1/desks/main')
    await api(context, 'PUT', '/api/workspaces/1/desks/main/layout', { version: desk.version, layout: SAVED_DESK })
    await page.setViewportSize({ width, height: 844 })
    await page.goto('/w/1/home')
    const button = page.getByRole('button', { name: 'Tabs, 3 open' })
    await button.waitFor()
    const box = await button.boundingBox()
    assert.ok(
      box.x >= 0 && box.x + box.width <= width,
      `the button is inside the ${width}px screen: ${JSON.stringify(box)}`,
    )
    const home = where === 'phone' ? page.getByRole('banner', { name: 'App bar' }) : page.getByRole('main')
    assert.equal(await home.getByRole('button', { name: 'Tabs, 3 open' }).count(), 1)
    assert.equal(await page.getByRole('tablist').count(), 0)

    await button.click()
    const list = page.getByRole('dialog', { name: 'Tabs' })
    await list.waitFor()
    assert.deepEqual(await list.getByRole('heading', { level: 3 }).allTextContents(), ['Pane 1', 'Pane 2'])
    assert.equal(await list.getByRole('button', { name: 'Boards', exact: true }).count(), 1)
    await page.keyboard.press('Escape')
    await list.waitFor({ state: 'detached' })
    await focusOn(button, 'focus is back on the button')

    await button.click()
    await list.getByRole('button', { name: 'Boards', exact: true }).click()
    await list.waitFor({ state: 'detached' })
    await page.waitForURL('**/w/1/boards')
    await page.locator('.desk-pane[data-place="tc"]').waitFor()
  })
}

async function saveDesk(context) {
  const desk = await api(context, 'GET', '/api/workspaces/1/desks/main')
  await api(context, 'PUT', '/api/workspaces/1/desks/main/layout', { version: desk.version, layout: SAVED_DESK })
}

scenario('at 390px Tab and Shift+Tab stay in the open Tabs list, never reaching the covered bar', async (s) => {
  const { page, context } = s
  await setUp(s)
  await saveDesk(context)
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto('/w/1/home')
  const button = page.getByRole('button', { name: 'Tabs, 3 open' })
  await button.waitFor()
  await button.focus()
  await page.keyboard.press('Enter')
  const list = page.getByRole('dialog', { name: 'Tabs' })
  await list.waitFor()
  const inside = () =>
    page.evaluate(() => document.activeElement?.closest('[role="dialog"]') !== null && document.hasFocus())
  const last = list.getByRole('button').last()
  await page.keyboard.press('Shift+Tab')
  assert.equal(await inside(), true, 'after the first Shift+Tab the focus is in the list, not on the body')
  assert.equal(await last.evaluate((el) => el === document.activeElement), true, 'it wrapped to the last control')
  await page.keyboard.press('Tab')
  assert.equal(await inside(), true, 'after Tab from the last control the focus is in the list')
  assert.equal(
    await list.getByRole('button', { name: 'Close', exact: true }).evaluate((el) => el === document.activeElement),
    true,
    'it wrapped to the first control',
  )
  for (const key of ['Tab', 'Tab', 'Tab', 'Tab', 'Tab', 'Tab', 'Tab', 'Tab', 'Shift+Tab', 'Shift+Tab', 'Shift+Tab']) {
    await page.keyboard.press(key)
    assert.equal(await inside(), true, `after ${key} the focus is in the list, not behind it`)
  }
  await page.keyboard.press('Escape')
  await list.waitFor({ state: 'detached' })
  await focusOn(button, 'focus is back on the button')
})

scenario('at 390px dismissing the desktop tip with the keyboard keeps the focus in the open Tabs list', async (s) => {
  const { page, context } = s
  await setUp(s)
  await saveDesk(context)
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto('/w/1/home')
  const button = page.getByRole('button', { name: 'Tabs, 3 open' })
  await button.waitFor()
  await button.focus()
  await page.keyboard.press('Enter')
  const list = page.getByRole('dialog', { name: 'Tabs' })
  await list.waitFor()
  assert.equal(await list.getByText(/Shift-click/).count(), 0, 'the list does not offer a shortcut it cannot run')
  const inside = () =>
    page.evaluate(() => document.activeElement?.closest('[role="dialog"]') !== null && document.hasFocus())
  const dismiss = list.getByRole('button', { name: 'Dismiss desktop tip' })
  await dismiss.focus()
  await page.keyboard.press('Enter')
  await dismiss.waitFor({ state: 'detached' })
  assert.equal(await inside(), true, 'after the tip goes the focus is still in the list, not on the body')
  await page.keyboard.press('Tab')
  assert.equal(await inside(), true, 'Tab after dismissing stays in the list')
  await page.keyboard.press('Escape')
  await page.keyboard.press('Escape')
  await list.waitFor({ state: 'detached' })
})

scenario(
  'at 390px with a card open behind Tabs, Escape closes Tabs first and the card on the second press',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    await saveDesk(context)
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((x) => x.kind === 'private')
    const base = `/api/workspaces/1/spaces/${space.id}/boards`
    const { boards } = await api(context, 'GET', base)
    await api(context, 'POST', `${base}/${boards[0].id}/cards`, { title: 'Write the launch post', column: 'todo' })
    await page.setViewportSize({ width: 390, height: 844 })
    await page.goto('/w/1/boards')
    await page.getByRole('button', { name: /^Write the launch post/ }).click()
    const card = page.getByRole('region', { name: 'Write the launch post' })
    await card.waitFor()
    const button = page.getByRole('button', { name: /^Tabs, \d+ open$/ })
    await button.focus()
    await page.keyboard.press('Enter')
    const list = page.getByRole('dialog', { name: 'Tabs' })
    await list.waitFor()
    await page.keyboard.press('Escape')
    await list.waitFor({ state: 'detached' })
    assert.equal(await card.count(), 1, 'the card is still open after the first Escape')
    await page.keyboard.press('Escape')
    await card.waitFor({ state: 'detached' })
  },
)

scenario('the desk is one pane at and below 56.25rem and the wide desk one pixel above', async (s) => {
  const { page, context } = s
  await setUp(s)
  await saveDesk(context)
  const shown = async () => ({
    tablists: await page.getByRole('tablist').count(),
    tabs: await page.getByRole('button', { name: 'Tabs, 3 open' }).count(),
  })
  await page.setViewportSize({ width: 900, height: 900 })
  await page.goto('/w/1/home')
  await page.getByRole('button', { name: 'Tabs, 3 open' }).waitFor()
  assert.deepEqual(await shown(), { tablists: 0, tabs: 1 }, 'at 900px')
  await page.setViewportSize({ width: 901, height: 900 })
  await page.getByRole('tablist').first().waitFor()
  assert.deepEqual(await shown(), { tablists: 2, tabs: 0 }, 'at 901px')
  await page.setViewportSize({ width: 899, height: 900 })
  await page.getByRole('button', { name: 'Tabs, 3 open' }).waitFor()
  assert.deepEqual(await shown(), { tablists: 0, tabs: 1 }, 'at 899px')
  await page.setViewportSize({ width: 900, height: 900 })
  await page.waitForTimeout(300)
  assert.deepEqual(await shown(), { tablists: 0, tabs: 1 }, 'back at 900px')
})

scenario(
  'at 390px a pane’s only tab cannot be closed, and closing another tab leaves the saved split and sizes',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    await saveDesk(context)
    await page.setViewportSize({ width: 390, height: 844 })
    await page.goto('/w/1/home')
    await page.getByRole('button', { name: 'Tabs, 3 open' }).click()
    const list = page.getByRole('dialog', { name: 'Tabs' })
    await list.waitFor()
    assert.equal(await list.getByRole('button', { name: 'Close Boards' }).count(), 0)
    await list.getByRole('button', { name: 'Close Files & Docs' }).click()
    assert.equal(await list.getByRole('button', { name: /^Close / }).count(), 0)
    let saved
    for (let i = 0; i < 40; i++) {
      saved = (await api(context, 'GET', '/api/workspaces/1/desks/main')).layout
      if (saved.root.children?.[0].tabs.length === 1) break
      await page.waitForTimeout(250)
    }
    assert.equal(saved.root.split, 'row')
    assert.deepEqual(saved.root.sizes, [0.6, 0.4])
    assert.deepEqual(
      saved.root.children.map((c) => c.tabs.length),
      [1, 1],
    )
  },
)

scenario('at 820px a press on the page behind the open Tabs list keeps the focus in the list', async (s) => {
  const { page, context } = s
  await setUp(s)
  await saveDesk(context)
  await page.setViewportSize({ width: 820, height: 844 })
  await page.goto('/w/1/home')
  const button = page.getByRole('button', { name: 'Tabs, 3 open' })
  await button.waitFor()
  await button.focus()
  await page.keyboard.press('Enter')
  const list = page.getByRole('dialog', { name: 'Tabs' })
  await list.waitFor()
  await page.waitForFunction(() => document.getAnimations().every((a) => a.playState !== 'running'))
  const box = await list.boundingBox()
  assert.ok(box.x > 160, `the page is left uncovered at the press: ${JSON.stringify(box)}`)
  const inside = () =>
    page.evaluate(() => document.activeElement?.closest('[role="dialog"]') !== null && document.hasFocus())
  await page.mouse.click(120, 350)
  assert.equal(await list.count(), 1, 'the list stays open')
  assert.equal(await inside(), true, 'after the press the focus is in the list, not on the body')
  await page.keyboard.press('Shift+Tab')
  assert.equal(await inside(), true, 'after Shift+Tab the focus is in the list')
  await page.keyboard.press('Shift+Tab')
  assert.equal(await inside(), true, 'after a second Shift+Tab the focus is still in the list')
  await list.getByRole('button', { name: 'Close', exact: true }).click()
  await list.waitFor({ state: 'detached' })
  await focusOn(button, 'focus is back on the button')
})

scenario(
  'at 390px a desk conflict asks over the open Tabs list: the first Escape closes the question, the second the list, and the draft stays',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((x) => x.kind === 'private')
    await api(context, 'PUT', `/api/workspaces/1/spaces/${space.id}/docs/draft.md`, { content: '# Saved version\n' })
    const group = (active, order) => ({
      group: 'ga',
      active,
      tabs: order.map(([id, name]) => ({ id, path: `/w/1/${name}` })),
    })
    const desk = '/api/workspaces/1/desks/main'
    const first = await api(context, 'GET', desk)
    await api(context, 'PUT', `${desk}/layout`, {
      version: first.version,
      layout: {
        v: 1,
        focus: 'ga',
        root: group('ta', [
          ['ta', 'knowledge'],
          ['tb', 'home'],
          ['tc', 'boards'],
        ]),
      },
    })
    await page.setViewportSize({ width: 390, height: 844 })
    await page.goto('/w/1/knowledge')
    // Opening the document saves its path. Let that save finish so closing Home
    // triggers the conflict while the Tabs list is open.
    const [saved] = await Promise.all([
      page.waitForResponse((r) => r.url().endsWith(`${desk}/layout`) && r.request().method() === 'PUT'),
      page
        .getByRole('list', { name: 'Documents' })
        .getByRole('button', { name: /^draft\.md/ })
        .click(),
    ])
    assert.equal(saved.status(), 200)
    await page.getByRole('button', { name: 'Edit', exact: true }).click()
    const editor = page.getByLabel('Edit the document').getByLabel('Text')
    await editor.fill('unsaved draft')
    const button = page.getByRole('button', { name: 'Tabs, 3 open' })
    await button.focus()
    await page.keyboard.press('Enter')
    const list = page.getByRole('dialog', { name: 'Tabs' })
    await list.waitFor()
    const { version } = await saved.json()
    await api(context, 'PUT', `${desk}/layout`, {
      version,
      layout: {
        v: 1,
        focus: 'ga',
        root: group('ta', [
          ['ta', 'knowledge'],
          ['tc', 'boards'],
          ['tb', 'home'],
        ]),
      },
    })
    await list.getByRole('button', { name: 'Close Home' }).click()
    const asking = page.getByRole('alertdialog', { name: 'Discard your changes' })
    await asking.waitFor()
    await page.waitForFunction(() => document.activeElement?.closest('[role="alertdialog"]') !== null)
    await page.keyboard.press('Escape')
    await asking.waitFor({ state: 'detached' })
    assert.equal(await list.count(), 1, 'the Tabs list is still open after the first Escape')
    await page.keyboard.press('Escape')
    await list.waitFor({ state: 'detached' })
    assert.equal(await editor.inputValue(), 'unsaved draft')
  },
)
