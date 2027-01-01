import assert from 'node:assert/strict'
import { focusOn, scenario, setUp } from '../support.mjs'

scenario(
  'the update toast sits at the top, takes no space from the workspace, and Update later restores keyboard focus',
  async (s) => {
    const { page } = s
    await page.addInitScript(() => Reflect.deleteProperty(Navigator.prototype, 'serviceWorker'))
    let version = 'v1.0.0'
    await page.route('**/api/**', async (route) => {
      if (route.request().resourceType() === 'eventsource') return route.continue()
      const response = await route.fetch()
      await route.fulfill({ response, headers: { ...response.headers(), 'x-taskto-version': version } })
    })
    await page.emulateMedia({ reducedMotion: 'no-preference' })
    await setUp(s)
    const shell = page.locator('.ui-shell')
    const before = await shell.boundingBox()
    version = 'v1.1.0'
    await page.getByRole('navigation', { name: 'Sections' }).getByRole('link', { name: 'Notifications' }).click()
    const later = page.getByRole('button', { name: 'Update later' })
    const reload = page.getByRole('button', { name: 'Reload', exact: true })
    const notice = page.locator('.ui-pinned-toast')
    await reload.waitFor()
    const motion = () => notice.evaluate((toast) => getComputedStyle(toast).animationName)
    assert.equal(await motion(), 'ui-pinned-toast-in')
    await page.emulateMedia({ reducedMotion: 'reduce' })
    assert.equal(await motion(), 'none')
    assert.deepEqual(await shell.boundingBox(), before, 'the toast takes no space from the workspace')
    for (const viewport of [
      { width: 1920, height: 925 },
      { width: 320, height: 568 },
      { width: 390, height: 300 },
      { width: 3440, height: 1440 },
    ]) {
      await page.setViewportSize(viewport)
      const work = await shell.boundingBox()
      const toast = await notice.boundingBox()
      assert.ok(Math.abs(work.height - viewport.height) < 1, 'the workspace keeps the full height')
      const bar = viewport.width <= 768 ? await page.getByRole('banner', { name: 'App bar' }).boundingBox() : null
      const top = bar ? bar.y + bar.height : 0
      assert.ok(toast.y >= top && toast.y <= top + 16, 'the toast is at the top, under a phone’s app bar')
      assert.ok(toast.height <= (viewport.width > 640 ? 64 : 120), `a ${toast.height}px toast is small`)
      assert.ok(toast.x >= 0 && toast.x + toast.width <= viewport.width, 'the toast fits the width')
      assert.ok(Math.abs(toast.x + toast.width / 2 - viewport.width / 2) <= 1, 'the toast is centred')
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
    await focusOn(settings)
  },
  { viewport: { width: 1920, height: 925 }, touch: true },
)
