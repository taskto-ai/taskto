import assert from 'node:assert/strict'
import { resolve } from 'node:path'
import { test } from 'node:test'
import { chromium } from 'playwright'
import { createServer } from 'vite'

test('the component gallery keeps translated controls and long values inside their specimens', async (t) => {
  const server = await createServer({
    root: resolve(import.meta.dirname, '..'),
    server: { host: '127.0.0.1', port: 0 },
  })
  t.after(() => server.close())
  await server.listen()
  const browser = await chromium.launch()
  t.after(() => browser.close())
  for (const [locale, theme, dir] of [
    ['en', 'light', 'ltr'],
    ['pt-BR', 'dark', 'rtl'],
  ]) {
    const page = await browser.newPage({ locale, hasTouch: true, reducedMotion: 'reduce' })
    await page.goto(`${server.resolvedUrls.local[0]}_gallery?theme=${theme}&dir=${dir}`, { waitUntil: 'commit' })
    await page.locator('.ui-gallery-section[aria-label="Rows"] .ui-row').first().waitFor({ timeout: 90_000 })
    await page.evaluate(() => document.fonts.ready)
    assert.equal(await page.locator('html').getAttribute('lang'), locale)
    for (const width of [320, 390, 820, 1280, 1920, 3440]) {
      await page.setViewportSize({ width, height: 925 })
      const errors = await page.evaluate(() => {
        const issues = []
        if (document.documentElement.scrollWidth > innerWidth + 1) issues.push('page')
        for (const item of document.querySelectorAll(
          '.ui-gallery-section, .ui-gallery-switches, .ui-row, .ui-segmented',
        )) {
          if (item.scrollWidth > item.clientWidth + 1) issues.push(item.ariaLabel ?? item.className)
        }
        for (const radio of document.querySelectorAll('.ui-segment-input')) {
          const rect = radio.getBoundingClientRect()
          if (rect.width < 44 || rect.height < 44) issues.push(radio.value)
        }
        return issues
      })
      assert.deepEqual(errors, [], `${locale} at ${width}px: ${errors.join(', ')}`)
    }
    await page.setViewportSize({ width: 320, height: 800 })
    for (const selector of ['.ui-row-status .ui-badge', '.ui-empty-title', '.ui-field-label', '.ui-notice-text']) {
      const overflow = await page
        .locator(selector)
        .first()
        .evaluate((el) => {
          const specimen = el.closest('.ui-gallery-specimen, .ui-gallery-section')
          el.textContent = 'Unbroken'.repeat(20)
          return Math.max(el.scrollWidth - el.clientWidth, specimen.scrollWidth - specimen.clientWidth)
        })
      assert.ok(overflow <= 1, `${selector} overflows by ${overflow}px in ${locale}`)
    }
    await page.locator('.ui-gallery-section[aria-label="Dialog"]').getByRole('button').click()
    const dialog = page.getByRole('dialog')
    const overflow = await dialog.evaluate((el) => {
      const body = el.querySelector('.ui-dialog-body')
      const value = document.createElement('p')
      value.textContent = 'Unbroken'.repeat(20)
      el.querySelector('.ui-dialog-description').textContent = value.textContent
      body.append(value)
      return Math.max(body.scrollWidth - body.clientWidth, el.scrollWidth - el.clientWidth)
    })
    assert.ok(overflow <= 1, `dialog overflows by ${overflow}px in ${locale}`)
    await page.keyboard.press('Escape')
    await dialog.waitFor({ state: 'hidden' })
    await page.close()
  }
})
