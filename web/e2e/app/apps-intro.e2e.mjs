import assert from 'node:assert/strict'
import { mkdirSync } from 'node:fs'
import { join } from 'node:path'
import { api, resultsDir, scenario, setUp } from '../support.mjs'

for (const width of [1440, 390]) {
  scenario(
    `Apps introduction and gallery states at ${width}px`,
    async (s) => {
      const { page, context } = s
      await setUp(s)
      const out = join(resultsDir, 'apps-intro')
      mkdirSync(out, { recursive: true })
      await page.goto('/w/1/apps')
      await page.getByText('No apps yet', { exact: true }).waitFor()
      assert.equal(await page.getByRole('link', { name: 'Build an app' }).count(), 1)
      await page.screenshot({ path: join(out, `empty-${width}.png`), fullPage: true })
      const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
      const space = spaces.find((x) => x.kind === 'private')
      await api(context, 'POST', `/api/workspaces/1/spaces/${space.id}/app-templates/expense-tracker/install`, {})
      await page.reload()
      await page.getByRole('link', { name: 'Expense tracker', exact: true }).waitFor()
      await page.screenshot({ path: join(out, `populated-${width}.png`), fullPage: true })
      await page.goto('/w/1/apps/templates')
      await page.getByText(/The app gallery is not configured/).waitFor()
      await page.getByText(/The app gallery is not configured/).scrollIntoViewIfNeeded()
      await page.screenshot({ path: join(out, `gallery-off-${width}.png`), fullPage: true })
      const { templates } = await api(context, 'GET', '/api/workspaces/1/app-templates')
      await page.route('**/api/workspaces/1/app-gallery', (route) =>
        route.fulfill({
          json: {
            apps: [{ ...templates[0], id: 'synthetic-gallery', name: 'Example gallery app' }],
            status: 'ok',
            expires_at: '2099-01-01T00:00:00Z',
          },
        }),
      )
      await page.reload()
      await page.getByText('Example gallery app').waitFor()
      await page.getByText(/Their authenticity is checked/).waitFor()
      await page.getByRole('heading', { name: 'App gallery' }).scrollIntoViewIfNeeded()
      await page.screenshot({ path: join(out, `gallery-on-${width}.png`), fullPage: true })
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true)
    },
    { viewport: { width, height: 900 }, touch: width === 390 },
  )
}
