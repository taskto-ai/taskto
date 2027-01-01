import assert from 'node:assert/strict'
import { api, scenario, setUp, TOUCH_TARGET } from '../support.mjs'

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
  ['/w/1/settings/data', 'Your data and account'],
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
      const summaries = page.locator('summary, .ui-disclosure-button')
      assert.ok((await summaries.count()) > 0, 'the page has a disclosure')
      assert.deepEqual(await tooSmall(page, 'summary, .ui-disclosure-button', false), [])
      const first = summaries.first()
      const isOpen = () =>
        first.evaluate((el) => el.closest('details')?.open ?? el.getAttribute('aria-expanded') === 'true')
      const was = await isOpen()
      await first.click()
      assert.equal(await isOpen(), !was, 'the disclosure still opens and closes')
    },
    { viewport: TABLET, touch: true },
  )
}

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
