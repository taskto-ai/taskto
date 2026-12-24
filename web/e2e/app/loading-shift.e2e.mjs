import assert from 'node:assert/strict'
import { scenario, setUp } from '../support.mjs'

const PAGES = ['home', 'conversations', 'boards', 'knowledge', 'apps']
const SLOW_MS = 700
const GOOD_SHIFT = 0.1

async function watchShifts(page) {
  await page.addInitScript(() => {
    window.__shift = 0
    new PerformanceObserver((list) => {
      for (const entry of list.getEntries()) if (!entry.hadRecentInput) window.__shift += entry.value
    }).observe({ type: 'layout-shift', buffered: true })
  })
}

async function slowApi(page, match = /\/api\//) {
  await page.route(match, async (route) => {
    await new Promise((resolve) => setTimeout(resolve, SLOW_MS))
    await route.continue().catch(() => {})
  })
}

const homeTop = (page) =>
  page
    .getByRole('navigation', { name: 'Sections' })
    .getByRole('link', { name: 'Home', exact: true })
    .evaluate((el) => el.getBoundingClientRect().top)

scenario(
  'the desk switcher has its row before the desks load and the sidebar does not move when they arrive',
  async (s) => {
    const { page } = s
    await setUp(s)
    let release
    const held = new Promise((resolve) => {
      release = resolve
    })
    await page.route(/\/api\/workspaces\/\d+\/desks\/main(\?.*)?$/, async (route) => {
      if (route.request().method() !== 'GET') return route.continue()
      await held
      await route.continue().catch(() => {})
    })
    await page.goto('/w/1/apps')
    const nav = page.getByRole('navigation', { name: 'Sections' })
    await nav.getByRole('link', { name: 'Home', exact: true }).waitFor()
    const row = page.locator('.ui-shell-desk-slot button')
    await row.waitFor()
    assert.match(await row.innerText(), /Your main desktop/, 'the row names the main desk before the desks load')
    assert.equal(await page.locator('.desk-pane').count(), 0, 'the desks are still loading')
    await page.getByRole('heading', { level: 1, name: 'Apps' }).waitFor()
    const skeleton = page.locator('.ui-shell-main .ui-skeleton-block')
    const main = await page.locator('.ui-shell-main').boundingBox()
    assert.ok((await skeleton.boundingBox()).width > main.width / 2, 'the skeleton fills the page')
    const before = await homeTop(page)
    release()
    await page.locator('.desk-pane').first().waitFor()
    await page.waitForTimeout(300)
    assert.equal(await homeTop(page), before, 'Home stays where it was drawn')
    assert.equal(await page.locator('.ui-shell-desk-slot button').count(), 1)
  },
)

scenario('Home stays stable when the checklist arrives before widgets and model choices', async (s) => {
  const { page } = s
  await setUp(s)
  await watchShifts(page)
  const paint = () =>
    page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))))
  const hold = async (path) => {
    const { promise, resolve } = Promise.withResolvers()
    await page.route(`**/api/workspaces/1/${path}`, async (route) => {
      await promise
      await route.continue()
    })
    return resolve
  }
  const showChecklist = await hold('checklist')
  const showHome = await hold('home')
  const showModels = await hold('models')
  await page.goto('/w/1/home')
  await page.locator('.ui-home-cell-skeleton').first().waitFor()
  await paint()
  showChecklist()
  await page.getByRole('region', { name: 'Set up your workspace' }).waitFor()
  await paint()
  showHome()
  await page.getByRole('button', { name: 'Add to Home', exact: true }).waitFor()
  await paint()
  showModels()
  await page.getByRole('link', { name: 'Open Files & Docs', exact: true }).waitFor()
  await paint()
  const shift = await page.evaluate(() => window.__shift)
  console.log(`layout shift on Home with the checklist first: ${shift.toFixed(3)}`)
  assert.ok(shift < GOOD_SHIFT, `Home shifted ${shift.toFixed(3)} with the checklist first`)
})

for (const name of PAGES) {
  scenario(`${name} on a slow connection shifts its layout less than ${GOOD_SHIFT}`, async (s) => {
    const { page } = s
    await setUp(s)
    await watchShifts(page)
    await slowApi(page)
    await page.goto(`/w/1/${name}`)
    const homeAt = await page
      .getByRole('navigation', { name: 'Sections' })
      .getByRole('link', { name: 'Home', exact: true })
      .evaluate((el) => el.getBoundingClientRect().top)
    await page.locator('.desk-pane').first().waitFor()
    await page.waitForLoadState('networkidle')
    await page.waitForTimeout(SLOW_MS)
    const shift = await page.evaluate(() => window.__shift)
    console.log(`layout shift on ${name}: ${shift.toFixed(3)}`)
    assert.ok(shift < GOOD_SHIFT, `${name} shifted ${shift.toFixed(3)}`)
    assert.equal(await homeTop(page), homeAt, 'the sidebar did not move')
  })
}

scenario('a desk with two tabs has no placeholder in the sidebar while it loads', async (s) => {
  const { page } = s
  await setUp(s)
  await page.goto('/w/1/apps')
  await page.locator('.desk-pane').first().waitFor()
  await page.locator('.ui-shell-desk-slot button').click()
  await page.getByRole('menuitem', { name: 'New tab' }).click()
  await page.locator('.desk-bar button').first().waitFor()
  await page.waitForFunction(() => document.querySelector('.ui-shell-desk-slot button') === null)
  const saved = async () =>
    page.evaluate(async () => {
      const reply = await fetch('/api/workspaces/1/desks/main')
      const { layout } = await reply.json()
      return layout?.root?.tabs?.length === 2
    })
  for (let tries = 0; tries < 50 && !(await saved()); tries += 1) await page.waitForTimeout(100)
  assert.ok(await saved(), 'the desk with two tabs is saved before the page is reloaded')
  const homeAt = await homeTop(page)
  let release
  const held = new Promise((resolve) => {
    release = resolve
  })
  await page.route(/\/api\/workspaces\/\d+\/desks\/main(\?.*)?$/, async (route) => {
    if (route.request().method() !== 'GET') return route.continue()
    await held
    await route.continue().catch(() => {})
  })
  await page.reload()
  await homeTop(page)
  assert.equal(await page.locator('.desk-pane').count(), 0, 'the desk is still loading')
  assert.equal(await page.locator('.ui-shell-desk-slot button').count(), 0, 'no placeholder while it loads')
  assert.equal(await homeTop(page), homeAt, 'the sidebar is where the loaded desk puts it')
  release()
  await page.locator('.desk-bar button').first().waitFor()
  assert.equal(await page.locator('.ui-shell-desk-slot button').count(), 0)
  assert.equal(await homeTop(page), homeAt, 'the sidebar did not move')
})

scenario(
  'apps on a slow connection on a phone shifts its layout less than 0.1 and draws no desk switcher',
  async (s) => {
    const { page } = s
    await setUp(s)
    await watchShifts(page)
    await slowApi(page)
    await page.goto('/w/1/apps')
    await page.locator('.ui-shell-main').waitFor()
    await page.locator('.desk-pane, .ui-page').first().waitFor()
    await page.waitForLoadState('networkidle')
    await page.waitForTimeout(SLOW_MS)
    const shift = await page.evaluate(() => window.__shift)
    console.log(`layout shift on apps at 390px: ${shift.toFixed(3)}`)
    assert.ok(shift < GOOD_SHIFT, `apps shifted ${shift.toFixed(3)}`)
    assert.equal(await page.locator('.ui-shell-desk-slot button').count(), 0)
  },
  { viewport: { width: 390, height: 844 }, touch: true },
)
