import assert from 'node:assert/strict'
import { scenario, setUp, smallTargets } from '../support.mjs'

const MODEL_NAME = `a-model-that-reasons-${'with-a-very-long-unbroken-name-'.repeat(3)}end`

const meta = (effort) => ({
  id: 1,
  workspace_id: 1,
  title: 'Plans',
  archived_at: null,
  created_at: '2026-12-06T10:00:00.000Z',
  updated_at: '2026-12-06T10:00:00.000Z',
  cli_permissions: 'ask',
  effort,
  origin: null,
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
})

async function mock(page, patches) {
  let effort = null
  await page.route(/\/api\/workspaces\/1\/conversations\/1$/, async (route) => {
    const request = route.request()
    if (request.method() === 'PATCH') {
      const body = request.postDataJSON()
      patches.push(body)
      effort = body.effort === 'default' ? null : body.effort
    }
    await route.fulfill({ json: meta(effort) })
  })
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/model$/, (route) =>
    route.fulfill({ json: { provider: 'gateway', model_id: 'think' } }),
  )
  await page.route(/\/api\/workspaces\/1\/models$/, (route) =>
    route.fulfill({
      json: {
        providers: [
          {
            provider: 'gateway',
            name: 'Gateway',
            scope: 'workspace',
            models: [{ id: 'think', name: MODEL_NAME, reasoning: true, effort: true }],
          },
        ],
      },
    }),
  )
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/events$/, (route) =>
    route.fulfill({
      status: 200,
      headers: { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-store' },
      body: `data: ${JSON.stringify({ type: 'value', value: { entries: [], docs: { 'pi.live': {} } } })}\n\n`,
    }),
  )
}

const inside = (page, selector) =>
  page.locator(selector).evaluateAll((els) =>
    els
      .map((el) => ({ el, r: el.getBoundingClientRect() }))
      .filter(({ r }) => r.width > 0 && (r.left < -0.5 || r.right > document.documentElement.clientWidth + 0.5))
      .map(
        ({ el, r }) =>
          `${el.getAttribute('aria-label') || el.className} spans ${Math.round(r.left)}..${Math.round(r.right)}`,
      ),
  )

for (const [width, dir, scheme] of [
  [320, 'ltr', 'light'],
  [320, 'rtl', 'dark'],
  [390, 'ltr', 'dark'],
]) {
  scenario(
    `at ${width}px, 20px text, ${dir}, ${scheme}: the effort chip and its menu stay on screen, can be tapped, and Escape gives focus back`,
    async (s) => {
      const { page } = s
      await setUp(s)
      const patches = []
      await mock(page, patches)
      await page.emulateMedia({ colorScheme: scheme })
      await page.setViewportSize({ width, height: 844 })
      await page.goto('/w/1/conversations/1')
      const chip = page.getByRole('button', { name: /^Effort:/ })
      await chip.waitFor()
      await page.evaluate((direction) => {
        document.documentElement.style.setProperty('font-size', '20px')
        document.documentElement.dir = direction
      }, dir)
      await page.waitForTimeout(150)

      assert.equal(await page.locator('.ui-chat-toolbar').count(), 1)
      assert.equal(await page.locator('.ui-chat-effort .ui-chat-toolbar-chip').count(), 1)
      assert.deepEqual(await inside(page, '.ui-chat-toolbar, .ui-chat-toolbar button'), [])
      assert.deepEqual(await smallTargets(page, '.ui-chat-effort .ui-chat-toolbar-chip'), [])
      assert.equal(await page.evaluate(() => getComputedStyle(document.documentElement).fontSize), '20px')

      await chip.click()
      const menu = page.getByRole('menu')
      await menu.waitFor()
      assert.equal(await page.evaluate(() => document.documentElement.dir), dir)
      assert.deepEqual(await inside(page, '[role="menu"]'), [])
      assert.deepEqual(await smallTargets(page, '[role="menu"] [role="menuitemradio"]'), [])
      assert.equal(await page.getByRole('menuitemradio').count(), 4)

      await page.keyboard.press('Escape')
      await menu.waitFor({ state: 'hidden' })
      assert.equal(await chip.evaluate((el) => el === document.activeElement), true, 'focus is on the chip')

      await chip.click()
      await page.getByRole('menuitemradio', { name: 'High', exact: true }).click()
      await page
        .getByRole('button', { name: /^Effort:/ })
        .filter({ hasText: 'High effort' })
        .waitFor()
      assert.deepEqual(patches, [{ effort: 'high' }])
      assert.deepEqual(await inside(page, '.ui-chat-toolbar, .ui-chat-toolbar button'), [])
    },
    { touch: true },
  )
}
