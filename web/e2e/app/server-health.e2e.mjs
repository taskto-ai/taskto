import assert from 'node:assert/strict'
import { api, scenario, setUp, smallTargets } from '../support.mjs'

scenario(
  'server reports follow their pane and keep routine details keyboard accessible across refreshes',
  async (s) => {
    const { page } = s
    await setUp(s)
    const version = 'abcde12345'.repeat(4)
    const now = new Date().toISOString()
    const next = new Date(Date.now() + 86_400_000).toISOString()
    const status = {
      checked: now,
      looked: now,
      channel: 'main',
      recorded_version: version,
      last_run: { result: 'up-to-date', at: now },
    }
    let reads = 0
    await page.route('**/api/workspaces/1/updates', (route) => {
      reads++
      return route.fulfill({
        json: { configured: true, running_version: version, status, request: { available: true } },
      })
    })
    await page.route('**/api/workspaces/1/backup', (route) =>
      route.fulfill({
        json: {
          health: 'ok',
          last_success: now,
          reported_at: now,
          next_attempt: next,
          at: '03:15',
          last_snapshot: version,
        },
      }),
    )
    await page.goto('/w/1/server/status')
    await page.getByText('Software is up to date').waitFor()
    await page.getByText('Backup succeeded').waitFor()
    const reports = page.locator('.health-report')
    const health = page.locator('.server-health')
    const update = health.getByRole('button', { name: 'Update now' })
    assert.equal(await update.isVisible(), false)
    for (const summary of await health.locator('summary').all()) {
      await summary.focus()
      await page.keyboard.press('Enter')
    }
    await health.getByText(version).waitFor()
    await health.getByRole('link', { name: 'How to restore a backup' }).waitFor()
    const refresh = page.getByRole('button', { name: 'Refresh', exact: true })
    await refresh.click()
    await page.waitForFunction(() => !document.querySelector('.health-refresh[aria-busy]'))
    assert.equal(reads, 2)
    assert.equal(await update.isVisible(), true)
    await update.click()
    await page.getByRole('alertdialog').waitFor()
    await page.keyboard.press('Escape')
    await page.getByRole('alertdialog').waitFor({ state: 'hidden' })
    const pane = page.locator('.settings-layout')
    for (const [width, height, split] of [
      [320, 640],
      [390, 844],
      [844, 390],
      [820, 1180],
      [1280, 720],
      [1440, 900],
      [1920, 1080],
      [2560, 1080],
      [3440, 1440],
      [1920, 1080, 340],
    ]) {
      await page.setViewportSize({ width, height })
      await page.reload()
      await health.getByText('Backup succeeded').waitFor()
      await health.getByText('Software is up to date').waitFor()
      if (split)
        await pane.evaluate((el, size) => {
          el.style.inlineSize = `${size}px`
        }, split)
      for (const summary of await health.locator('summary').all()) await summary.press('Enter')
      const restore = health.getByRole('link', { name: 'How to restore a backup' })
      await restore.scrollIntoViewIfNeeded()
      const scrollOwners = await restore.evaluate((el) => {
        let count = 0
        for (let parent = el.parentElement; parent; parent = parent.parentElement) {
          if (/^(auto|scroll)$/.test(getComputedStyle(parent).overflowY) && parent.scrollHeight > parent.clientHeight)
            count++
        }
        return count
      })
      assert.ok(scrollOwners <= 1, `${width}×${height} has ${scrollOwners} vertical scroll areas`)
      const [a, b] = await reports.evaluateAll((els) => els.map((el) => el.getBoundingClientRect().toJSON()))
      if (width >= 1440 && !split) assert.equal(a.top, b.top)
      if (width <= 820 || split) assert.ok(b.top >= a.bottom - 1)
      const overflow = await health.evaluate((el) => {
        const page = el.closest('.settings-page')
        return Math.max(el.scrollWidth - el.clientWidth, page.scrollWidth - page.clientWidth)
      })
      assert.ok(overflow <= 1, `${width}×${height} overflow ${overflow}`)
      assert.deepEqual(await smallTargets(page, '.server-health :is(summary, a, button), .health-refresh'), [])
    }
    await pane.evaluate((el) => {
      el.style.removeProperty('inline-size')
    })
    await page.setViewportSize({ width: 1720, height: 720 })
    // Half the ultrawide viewport models the available CSS pixels at 200% browser zoom.
    await page.evaluate(() => {
      document.documentElement.dir = 'rtl'
    })
    const [first, second] = await reports.evaluateAll((els) => els.map((el) => el.getBoundingClientRect().toJSON()))
    assert.equal(first.top, second.top)
    assert.ok(first.left >= second.right, 'the first report is on the right in RTL')
    await page.evaluate(() => {
      document.documentElement.style.fontSize = '32px'
    })
    const enlarged = await reports.evaluateAll((els) => els.map((el) => el.getBoundingClientRect().toJSON()))
    assert.ok(enlarged[1].top >= enlarged[0].bottom - 1, 'reports stack when their rem-based widths cannot fit')
    await page.evaluate(() => {
      document.documentElement.removeAttribute('dir')
      document.documentElement.style.removeProperty('font-size')
    })
    await health.locator('summary').first().press('Space')
    assert.equal(await update.isVisible(), false)
    status.available = { version: 'a'.repeat(40), manual_upgrade: false }
    await refresh.click()
    await update.waitFor()
    await health.getByText(/Update available:/).waitFor()
    assert.equal(await health.getByText(version).isVisible(), false)
    await reports.nth(1).evaluate((el) => el.remove())
    const split = health.locator('.ui-page-split')
    assert.ok(await split.evaluate((el) => el.clientWidth - el.firstElementChild.clientWidth <= 1))
  },
  { touch: true, contextOptions: { reducedMotion: 'reduce' } },
)

scenario(
  'a backup failure and a long tool message fit a Portuguese phone screen',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    await api(context, 'PATCH', '/api/me', { locale: 'pt-BR' })
    const error = 'x'.repeat(300)
    const now = new Date().toISOString()
    await page.route('**/api/workspaces/1/backup', (route) =>
      route.fulfill({
        json: { health: 'failing', last_error: error, last_error_at: now, reported_at: now, at: '03:15' },
      }),
    )
    await page.goto('/w/1/server/status')
    await page.getByText('Mostrar detalhes').waitFor()
    await page.evaluate(() => {
      document.documentElement.dir = 'rtl'
    })
    const backup = page.getByRole('region', { name: 'Backups' })
    await backup.getByRole('link', { name: 'guia de restauração' }).waitFor()
    for (const summary of await backup.locator('summary').all()) await summary.press('Enter')
    await backup.getByText(error).scrollIntoViewIfNeeded()
    assert.ok(await backup.evaluate((el) => el.scrollWidth <= el.clientWidth + 1))
    assert.deepEqual(await smallTargets(page, '.health-report :is(summary, a, button)'), [])
  },
  { touch: true, viewport: { width: 320, height: 640 }, contextOptions: { colorScheme: 'dark' } },
)
