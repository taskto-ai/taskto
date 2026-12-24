import assert from 'node:assert/strict'
import { api, scenario, setUp, TOUCH_TARGET } from '../support.mjs'

const BOARD = JSON.stringify({ version: 1, shapes: [] })
const TABLET = { width: 820, height: 1100 }

const coarse = (page) => page.evaluate(() => matchMedia('(pointer: coarse)').matches)

const tooSmall = (page, selector, both) =>
  page.locator(selector).evaluateAll(
    (els, [min, bothWays]) =>
      els
        .map((el) => {
          const r = el.getBoundingClientRect()
          return {
            name: (el.getAttribute('aria-label') || el.textContent || '').trim().slice(0, 40),
            w: r.width,
            h: r.height,
          }
        })
        .filter((b) => b.h < min - 0.5 || (bothWays && b.w < min - 0.5)),
    [TOUCH_TARGET, both],
  )

for (const [path, heading] of [
  ['/w/1/settings/skills', 'Your skills'],
  ['/w/1/settings/tokens', 'Access tokens'],
  ['/w/1/admin/audit', 'Audit log'],
]) {
  scenario(
    `on a touch tablet every disclosure summary of ${path} is at least 44px high`,
    async (s) => {
      const { page } = s
      await setUp(s)
      await page.goto(path)
      await page.getByRole('heading', { name: heading, level: 1 }).waitFor()
      assert.equal(await coarse(page), true)
      const summaries = page.locator('summary')
      assert.ok((await summaries.count()) > 0, 'the page has a disclosure')
      assert.deepEqual(await tooSmall(page, 'summary', false), [])
      const details = page.locator('details').first()
      const was = await details.evaluate((el) => el.open)
      await details.locator('summary').first().click()
      assert.equal(await details.evaluate((el) => el.open), !was, 'the disclosure still opens and closes')
    },
    { viewport: TABLET, touch: true },
  )
}

scenario(
  'on a touch tablet every colour swatch of the whiteboard is a 44px target, and a mouse keeps the 20px swatch',
  async (s) => {
    const { page, context, browser, base } = s
    await setUp(s)
    const team = await api(context, 'POST', '/api/workspaces/1/spaces', { name: 'Team' })
    await api(context, 'PUT', `/api/workspaces/1/spaces/${team.id}/docs/plan.whiteboard.json`, {
      content_base64: Buffer.from(BOARD).toString('base64'),
    })
    const open = async (p) => {
      await p.goto(`/w/1/knowledge/${encodeURIComponent(`${team.id}:plan.whiteboard.json`)}`)
      await p.locator('.wb-stage').waitFor()
    }
    await open(page)
    assert.equal(await coarse(page), true)
    assert.equal((await page.locator('.wb-swatch').count()) > 0, true)
    assert.deepEqual(await tooSmall(page, '.wb-swatch', true), [])
    const pressed = page.locator('.wb-swatch[aria-pressed="true"]')
    assert.equal(await pressed.count(), 1)
    const next = page.locator('.wb-swatch[aria-pressed="false"]').first()
    const name = await next.getAttribute('aria-label')
    await next.click()
    assert.equal(await page.getByRole('button', { name, exact: true }).getAttribute('aria-pressed'), 'true')

    const mouse = await browser.newContext({
      baseURL: base,
      viewport: { width: 1280, height: 900 },
      storageState: await context.storageState(),
    })
    const desk = await mouse.newPage()
    await open(desk)
    assert.equal(await coarse(desk), false)
    const sizes = await desk
      .locator('.wb-swatch')
      .evaluateAll((els) => els.map((el) => [el.offsetWidth, el.offsetHeight]))
    assert.ok(sizes.length > 0)
    for (const size of sizes) assert.deepEqual(size, [20, 20])
    await mouse.close()
  },
  { viewport: TABLET, touch: true },
)

for (const [label, viewport, contextOptions] of [
  ['tablet', TABLET, { hasTouch: true }],
  ['desktop', { width: 1280, height: 900 }, {}],
]) {
  scenario(
    `the heading Files & Docs focuses after a search draws no focus ring (${label})`,
    async (s) => {
      const { page, context } = s
      await setUp(s)
      const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
      const space = spaces.find((candidate) => candidate.kind === 'private')
      await api(context, 'PUT', `/api/workspaces/1/spaces/${space.id}/docs/plan.md`, { content: '# Launch plan' })
      await page.setViewportSize(viewport)
      await page.goto('/w/1/knowledge')
      const box = page.getByRole('searchbox').first()
      await box.waitFor()
      await box.fill('launch')
      await box.press('Enter')
      const heading = page.getByRole('heading', { name: /^Results for/ })
      await heading.waitFor()
      if (contextOptions.hasTouch) {
        await page.waitForFunction(() => document.activeElement?.matches('[data-results-title]'))
      } else {
        await heading.evaluate((el) => el.focus())
      }
      assert.equal(await heading.evaluate((el) => el === document.activeElement), true, 'focus is on the heading')
      assert.equal(await heading.evaluate((el) => getComputedStyle(el).outlineStyle), 'none')
      await page.keyboard.press('Tab')
      const ring = await page.evaluate(() => {
        const el = document.activeElement
        return el ? getComputedStyle(el).outlineStyle : 'none'
      })
      assert.notEqual(ring, 'none', 'a control reached by Tab still shows its ring')
    },
    { touch: contextOptions.hasTouch === true },
  )
}
