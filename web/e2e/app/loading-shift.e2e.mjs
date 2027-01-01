import assert from 'node:assert/strict'
import { scenario, setUp } from '../support.mjs'

const PAGES = ['home', 'conversations', 'boards', 'knowledge', 'apps']
const SLOW_MS = 700
const GOOD_SHIFT = 0.1
const STEADY_SHIFT = 0.05
const DESKTOP = { width: 1280, height: 900 }
const PHONE = { width: 390, height: 844 }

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

const paint = (page) =>
  page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))))

async function hold(page, path, json) {
  const { promise, resolve } = Promise.withResolvers()
  await page.route(`**/api/workspaces/1/${path}`, async (route) => {
    await promise
    await (json ? route.fulfill({ json }) : route.continue())
  })
  return resolve
}

for (const [where, viewport] of [
  ['', DESKTOP],
  [' on a phone', PHONE],
]) {
  scenario(
    `Home stays stable when the checklist arrives before widgets and model choices${where}`,
    async (s) => {
      const { page } = s
      await setUp(s)
      await watchShifts(page)
      const showChecklist = await hold(page, 'checklist')
      const showHome = await hold(page, 'home')
      const showModels = await hold(page, 'models')
      await page.goto('/w/1/home')
      await page.locator('.ui-home-cell-skeleton').first().waitFor()
      await paint(page)
      showChecklist()
      await page.getByRole('region', { name: 'Set up your workspace' }).waitFor()
      await paint(page)
      showHome()
      await page.getByRole('button', { name: 'Add to Home', exact: true }).waitFor()
      await paint(page)
      const list = page.getByRole('region', { name: 'Set up your workspace' })
      const before = await list.boundingBox()
      showModels()
      await page.getByRole('link', { name: 'Open Files & Docs', exact: true }).waitFor()
      await page.getByText(/^No agent is available yet/).waitFor()
      await paint(page)
      assert.equal((await list.boundingBox()).y, before.y, 'the checklist stays where it was drawn')
      const shift = await page.evaluate(() => window.__shift)
      console.log(`layout shift on Home with the checklist first${where}: ${shift.toFixed(3)}`)
      assert.ok(shift < STEADY_SHIFT, `Home shifted ${shift.toFixed(3)} with the checklist first`)
    },
    { viewport },
  )

  scenario(
    `a setup checklist that arrives last does not push the recent conversations away${where}`,
    async (s) => {
      const { page } = s
      await setUp(s)
      await watchShifts(page)
      const at = '2026-01-01T10:00:00Z'
      const conversations = [1, 2, 3].map((id) => ({
        id,
        workspace_id: 1,
        title: `Plan ${id}`,
        role: 'owner',
        created_at: at,
        updated_at: at,
      }))
      const providers = [{ provider: 'test', name: 'Test', scope: 'workspace', models: [{ id: 'm', name: 'M' }] }]
      const showChecklist = await hold(page, 'checklist')
      ;(await hold(page, 'models', { providers }))()
      ;(await hold(page, 'conversations/recent', { conversations }))()
      await page.goto('/w/1/home')
      await page.getByRole('link', { name: 'Continue “Plan 1”' }).waitFor()
      await page.getByRole('button', { name: 'Add to Home', exact: true }).waitFor()
      await paint(page)
      assert.equal(await page.locator('.ui-home-cell-skeleton').first().isVisible(), true, 'its room is held')
      showChecklist()
      await page.getByRole('region', { name: 'Set up your workspace' }).waitFor()
      await page.getByRole('region', { name: 'Recent conversations' }).waitFor()
      await paint(page)
      const shift = await page.evaluate(() => window.__shift)
      console.log(`layout shift on Home with the checklist last${where}: ${shift.toFixed(3)}`)
      assert.ok(shift < STEADY_SHIFT, `Home shifted ${shift.toFixed(3)} with the checklist last`)
    },
    { viewport },
  )

  for (const last of ['recent files', 'recent conversations']) {
    scenario(
      `Home stays stable when the ${last} arrive last${where}`,
      async (s) => {
        const { page } = s
        await setUp(s)
        await watchShifts(page)
        const at = '2026-01-01T10:00:00Z'
        const providers = [{ provider: 'test', name: 'Test', scope: 'workspace', models: [{ id: 'm', name: 'M' }] }]
        const conversations = [1, 2, 3].map((id) => ({
          id,
          workspace_id: 1,
          title: `Plan ${id}`,
          role: 'owner',
          created_at: at,
          updated_at: at,
        }))
        const files = ['one.md', 'two.md', 'three.md'].map((path) => ({
          space_id: 2,
          space_name: 'Team',
          space_kind: 'shared',
          path,
          time: at,
        }))
        const show = {
          'recent conversations': await hold(page, 'conversations/recent', { conversations }),
          'recent files': await hold(page, 'recent-files', { files }),
        }
        ;(await hold(page, 'models', { providers }))()
        const first = Object.keys(show).find((name) => name !== last)
        show[first]()
        await page.goto('/w/1/home')
        await page.getByRole('region', { name: 'Set up your workspace' }).waitFor()
        await page.getByRole('button', { name: 'Add to Home', exact: true }).waitFor()
        await paint(page)
        assert.equal(await page.getByRole('region', { name: /^Recent/ }).count(), 0, 'the cards wait for each other')
        show[last]()
        await page.getByRole('region', { name: 'Recent files' }).waitFor()
        await page.getByRole('region', { name: 'Recent conversations' }).waitFor()
        await paint(page)
        const shift = await page.evaluate(() => window.__shift)
        console.log(`layout shift on Home with the ${last} last${where}: ${shift.toFixed(3)}`)
        assert.ok(shift < STEADY_SHIFT, `Home shifted ${shift.toFixed(3)} with the ${last} last`)
      },
      { viewport },
    )
  }
}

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
