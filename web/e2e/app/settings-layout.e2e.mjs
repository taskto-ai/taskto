import assert from 'node:assert/strict'
import { chromium } from 'playwright/test'
import { SETTINGS_HEADINGS } from '../screens.mjs'
import { api, scenario, setUp } from '../support.mjs'

const WIDTHS = [1440, 1024, 768, 390, 320]
const FIELD = 560

const measure = (field) => {
  const pane = document.querySelector('.settings-page')
  const inner = pane.querySelector(':scope > .ui-page-inner')
  const box = (el) => el.getBoundingClientRect()
  const name = (el) => `${el.tagName.toLowerCase()}.${el.className} “${el.textContent.trim().slice(0, 30)}”`
  const shown = (el) => el.checkVisibility() && box(el).width > 1 && !el.closest('.ui-visually-hidden')
  const all = (selector, root = pane) => [...root.querySelectorAll(selector)].filter(shown)
  const { left, right } = box(inner)
  const near = (a, b) => Math.abs(a - b) <= 1
  const faults = []
  const expect = (ok, what) => ok || faults.push(what)

  const framed =
    '.ui-panel, .ui-notice, .ui-table-scroll, li, dialog, .ui-field, .ui-switch, .capacity-overview, .settings-actions, .profile-picture, .ui-page-split, .chat-defaults'
  const onEdge = (el) => !el.parentElement.closest(framed) && !el.matches('.chat-defaults')
  const edge =
    '.ui-page-header, .settings-subnav, .settings-section, .settings-section-titles, .settings-filter-row, .ui-panel, .ui-notice, .ui-table-scroll, .settings-form, .settings-muted, .settings-fold, .ui-field:first-child'
  for (const el of all(edge).filter(onEdge))
    expect(near(box(el).left, left), `${name(el)} starts at ${box(el).left}, the page at ${left}`)
  for (const el of all('.ui-page-header, .settings-subnav, .ui-panel, .ui-notice, .ui-table-scroll').filter(onEdge))
    expect(near(box(el).right, right), `${name(el)} ends at ${box(el).right}, the page at ${right}`)

  const wide = '.settings-wide, .settings-form:has(.settings-wide)'
  for (const el of all('p, .ui-field, .settings-form, .settings-filter-row').filter((x) => !x.closest(wide)))
    expect(box(el).width <= field + 1, `${name(el)} is ${box(el).width}px wide`)
  const reading = Math.min(right, left + field)
  const single = all(
    '.settings-section > .ui-field, .settings-section > .settings-form, .ui-page-inner > .settings-form',
  )
  for (const el of single.filter((x) => onEdge(x) && !x.matches(wide)))
    expect(near(box(el).right, reading), `${name(el)} ends at ${box(el).right}, fields at ${reading}`)

  const layout = box(document.querySelector('.settings-layout'))
  const compact = getComputedStyle(document.querySelector('.settings-picker')).display !== 'none'
  const outer = compact ? layout : box(pane)
  expect(near(left - outer.left, outer.right - right), `gutters of ${left - outer.left} and ${outer.right - right}`)
  if (compact) {
    const controls = all('.settings-filter input, .settings-picker select', document).map(box)
    const start = Math.min(...controls.map((r) => r.left))
    const end = Math.max(...controls.map((r) => r.right))
    expect(near(start, left) && near(end, right), `the menu spans ${start} to ${end}, the page ${left} to ${right}`)
  }
  const bar = Math.max(...[pane, pane.parentElement].map((el) => el.offsetWidth - el.clientWidth))
  for (const el of [document.documentElement, ...document.querySelectorAll('.settings-frame, .settings-page')])
    expect(
      el.scrollWidth <= el.clientWidth + 1,
      `${el.className || 'page'} scrolls ${el.scrollWidth - el.clientWidth}px`,
    )

  expect(all('.ui-tabs').length <= 1, 'more than one row of tabs')
  for (const el of all('.ui-segmented')) expect(false, `${name(el)} looks like more tabs`)
  for (const el of all('summary')) {
    expect(getComputedStyle(el).listStyleType === 'none', `${name(el)} has the browser’s triangle`)
    expect(el.querySelector('.ui-icon'), `${name(el)} has no marker`)
  }

  const rows = all('.server-setting')
  const part = (selector) => rows.map((row) => row.querySelector(selector)).filter(Boolean)
  const same = (els, side, what) => {
    const at = els.map((el) => box(el)[side])
    expect(!at.length || near(Math.min(...at), Math.max(...at)), `${what} at ${[...new Set(at)].join(', ')}`)
  }
  same(part('.server-setting-label'), 'left', 'names start')
  same(part('.server-setting-value'), 'left', 'values start')
  same(part('.server-setting-action'), 'right', 'actions end')
  for (const row of rows) {
    const label = box(row.querySelector('.server-setting-label'))
    const value = box(row.querySelector('.server-setting-value'))
    const beside = value.left > label.left + 1
    const what = name(row)
    expect(!beside || value.left - label.left <= box(row).width / 2, `${what}: the value is over half a row away`)
    expect(!beside || Math.abs(value.top - label.top) <= 6, `${what}: the value is off its name’s line`)
    expect(beside || value.top - label.bottom <= 20, `${what}: the value is ${value.top - label.bottom}px below`)
    for (const edit of row.querySelectorAll('.server-setting-edit')) {
      const words = row.querySelector('.server-setting-label').textContent
      expect(edit.getAttribute('aria-label')?.includes(words), `${what}: its button doesn’t name it`)
      expect(!edit.querySelector('.ui-icon'), `${what}: its button has an icon`)
    }
  }
  return { faults, left: Math.round(left), right: Math.round(right), bar }
}

const rowEnds = () => {
  const faults = []
  let pairs = 0
  for (const row of document.querySelectorAll(
    '.settings-page .ui-rows:not([data-pane]) > .ui-row:not([data-actions-below])',
  )) {
    const part = (name) =>
      row.querySelector(`:scope > ${name}, :scope > .ui-row-end > ${name}`)?.getBoundingClientRect()
    const [main, status, actions] = ['.ui-row-main', '.ui-row-status', '.ui-row-actions'].map(part)
    if (!status || !actions) continue
    pairs += 1
    const edge = row.getBoundingClientRect()
    const style = getComputedStyle(row)
    const end = style.direction === 'rtl' ? actions.left - edge.left : edge.right - actions.right
    const name = `“${row.textContent.trim().slice(0, 30)}”`
    if (Math.abs(end - parseFloat(style.paddingInlineEnd)) > 1)
      faults.push(`${name}: its actions are ${end}px from the end`)
    if (status.top >= main.bottom !== actions.top >= main.bottom)
      faults.push(`${name}: its status and actions are split`)
    if (row.scrollWidth > row.clientWidth + 1) faults.push(`${name}: it overflows`)
  }
  return { faults, pairs }
}

const settled = async () => {
  const place = () => {
    const { left, right } = document.querySelector('.settings-page > .ui-page-inner').getBoundingClientRect()
    return `${left} ${right} ${document.documentElement.clientWidth}`
  }
  const limit = performance.now() + 10_000
  for (let still = 0, last = ''; still < 10 && performance.now() < limit; ) {
    await new Promise(requestAnimationFrame)
    const now = place()
    still = now === last ? still + 1 : 0
    last = now
  }
}

async function seed(context) {
  const secret = `${['sk', 'test'].join('_')}_${'a'.repeat(24)}`
  await api(context, 'POST', '/api/workspaces/1/spaces', { name: 'Product' })
  await api(context, 'POST', '/api/workspaces/1/invites', { email: 'guest@example.com', role: 'member' })
  await api(context, 'POST', '/api/workspaces/1/integrations', {
    provider: 'stripe',
    name: 'shop',
    secrets: { api_key: secret },
    settings: {},
    max_amount_minor: 50000,
    currencies: ['EUR'],
  })
}

const PAGES = Object.entries(SETTINGS_HEADINGS)
const PER_TEST = 12

for (let first = 0; first < PAGES.length; first += PER_TEST) {
  const tabs = PAGES.slice(first, first + PER_TEST)
  const named = `${tabs[0][0]} to ${tabs.at(-1)[0]}`
  scenario(`settings pages ${named} keep one edge, equal gutters and aligned rows at every width`, async (s) => {
    await setUp(s)
    await seed(s.context)
    const browser = await chromium.launch({ ignoreDefaultArgs: ['--hide-scrollbars'] })
    try {
      const context = await browser.newContext({ baseURL: s.base, storageState: await s.context.storageState() })
      const found = []
      const edges = new Map(WIDTHS.map((width) => [width, new Set()]))
      const bars = new Set()
      const page = await context.newPage()
      for (const [tab, heading] of tabs) {
        await page.goto(`/w/1/${tab}`)
        await page.getByRole('heading', { name: heading, level: 1, exact: true }).waitFor()
        await page.waitForFunction(() => !document.querySelector('.settings-page [aria-busy="true"]'))
        for (const width of WIDTHS) {
          await page.setViewportSize({ width, height: 900 })
          await page.evaluate(settled)
          const { faults, left, right, bar } = await page.evaluate(measure, FIELD)
          faults.push(...(await page.evaluate(rowEnds)).faults)
          found.push(...faults.map((fault) => `${tab} at ${width}: ${fault}`))
          if (tab !== 'admin/audit') edges.get(width).add(`${left} to ${right}`)
          bars.add(bar > 0)
        }
      }
      assert.deepEqual(found, [])
      for (const [width, seen] of edges)
        assert.equal(seen.size, 1, `pages sit at ${[...seen].join(' and ')} at ${width}px`)
      assert.ok(bars.has(true), 'no scrollbar took room, so the gutters prove nothing')
    } finally {
      await browser.close()
    }
  })
}

scenario('a pending invite keeps its status and its action together at the end of the row on a phone', async (s) => {
  const { page, context } = s
  await setUp(s)
  await seed(context)
  for (const locale of ['en', 'pt-BR']) {
    await api(context, 'PATCH', '/api/me', { locale })
    await page.goto('/w/1/admin/members')
    await page.getByText('guest@example.com').first().waitFor()
    for (const dir of ['ltr', 'rtl'])
      for (const width of [390, 320]) {
        await page.setViewportSize({ width, height: 844 })
        await page.evaluate((dir) => {
          document.documentElement.dir = dir
        }, dir)
        await page.evaluate(settled)
        const { faults, pairs } = await page.evaluate(rowEnds)
        assert.deepEqual(faults, [], `${locale} ${dir} at ${width}`)
        assert.ok(pairs > 0, 'no row has both a status and actions')
      }
  }
})
