import { mkdirSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium } from 'playwright'
import { createServer } from 'vite'

const web = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const out = resolve(process.argv[2] ?? join(web, 'screens/steps'))
const server = await createServer({
  root: web,
  configFile: join(web, 'vite.config.ts'),
  server: { port: 0, host: '127.0.0.1', fs: { strict: false } },
  logLevel: 'error',
})
await server.listen()
const browser = await chromium.launch()
const sizes = { desktop: { width: 1440, height: 1100 }, phone: { width: 390, height: 844 } }
mkdirSync(out, { recursive: true })
try {
  for (const scenario of ['steps-live', 'steps']) {
    for (const colorScheme of ['light', 'dark']) {
      for (const dir of ['ltr', 'rtl']) {
        for (const [size, viewport] of Object.entries(sizes)) {
          const page = await browser.newPage({ viewport, colorScheme, hasTouch: size === 'phone' })
          await page.goto(`${server.resolvedUrls.local[0]}e2e/conversation/index.html?s=${scenario}&dir=${dir}&lang=en`)
          const summary = page.locator('.ui-chat-tool .ui-disclosure-button').first()
          await summary.waitFor({ timeout: 15000 })
          const name = [scenario, colorScheme, dir, size].join('-')
          if (scenario === 'steps') {
            await page.screenshot({ path: join(out, `${name}-folded.png`) })
            await summary.click()
          }
          await page.locator('.ui-chat-steps').waitFor()
          await page.evaluate(() => document.fonts.ready)
          const wide = await page.evaluate(
            () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
          )
          if (wide > 0) throw new Error(`${name}: the page scrolls sideways by ${wide}px`)
          await page.locator('.ui-chat-transcript').evaluate((el) => {
            el.scrollTop = 0
          })
          await page.screenshot({ path: join(out, `${name}.png`) })
          if (scenario === 'steps') {
            await page.locator('.ui-chat-step-fold .ui-disclosure-button').last().click()
            await page.locator('.ui-chat-work > .ui-disclosure > .ui-disclosure-head > .ui-disclosure-button').click()
            await page.locator('.ui-chat-output').first().scrollIntoViewIfNeeded()
            await page.screenshot({ path: join(out, `${name}-raw.png`) })
          }
          await page.close()
        }
      }
    }
  }
} finally {
  await browser.close()
  await server.close()
}
