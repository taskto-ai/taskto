import assert from 'node:assert/strict'
import { scenario, setUp } from '../support.mjs'

scenario(
  'the update notice reserves space on desktop and phone and Later restores keyboard focus',
  async (s) => {
    const { page } = s
    await page.addInitScript(() => Reflect.deleteProperty(Navigator.prototype, 'serviceWorker'))
    let version = 'v1.0.0'
    await page.route('**/api/**', async (route) => {
      if (route.request().resourceType() === 'eventsource') return route.continue()
      const response = await route.fetch()
      await route.fulfill({ response, headers: { ...response.headers(), 'x-taskto-version': version } })
    })
    await setUp(s)
    const shell = page.locator('.ui-shell')
    const before = await shell.boundingBox()
    version = 'v1.1.0'
    await page.getByRole('navigation', { name: 'Sections' }).getByRole('link', { name: 'Notifications' }).click()
    const later = page.getByRole('button', { name: 'Later' })
    const reload = page.getByRole('button', { name: 'Reload to update' })
    const notice = page.locator('.ui-update')
    await reload.waitFor()
    assert.ok((await shell.boundingBox()).height < before.height, 'the workspace gives the notice its own space')
    for (const viewport of [
      { width: 1920, height: 925 },
      { width: 320, height: 568 },
      { width: 390, height: 300 },
      { width: 3440, height: 1440 },
    ]) {
      await page.setViewportSize(viewport)
      const work = await shell.boundingBox()
      const banner = await notice.boundingBox()
      assert.ok(work.y + work.height <= banner.y + 1, 'the notice sits below the workspace')
      assert.ok(banner.y + banner.height <= viewport.height + 1, 'the notice fits the viewport')
      for (const button of [later, reload]) {
        const box = await button.boundingBox()
        assert.ok(box.x >= 0 && box.x + box.width <= viewport.width + 1)
        assert.ok(box.height >= 44)
      }
    }
    const settings = page.getByRole('link', { name: 'Notification settings' })
    await settings.focus()
    await later.focus()
    await page.keyboard.press('Space')
    await notice.waitFor({ state: 'detached' })
    assert.ok(await settings.evaluate((link) => document.activeElement === link))
    assert.ok(Math.abs((await shell.boundingBox()).height - 1440) < 1, 'the workspace recovers the full height')
  },
  { viewport: { width: 1920, height: 925 }, touch: true },
)
