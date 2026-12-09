import { mkdirSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium } from 'playwright'
import { createServer } from 'vite'

const web = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const out = resolve(process.argv[2] ?? join(web, 'screens/activity'))
const server = await createServer({
  root: web,
  configFile: join(web, 'vite.config.ts'),
  server: { port: 0, host: '127.0.0.1', fs: { strict: false } },
  logLevel: 'error',
})
await server.listen()
const browser = await chromium.launch()
try {
  for (const lang of ['en', 'pt-BR']) {
    for (const [size, viewport] of Object.entries({
      desktop: { width: 1440, height: 900 },
      phone: { width: 390, height: 844 },
    })) {
      const page = await browser.newPage({ viewport })
      await page.goto(`${server.resolvedUrls.local[0]}e2e/conversation/index.html?s=activity&lang=${lang}`)
      await page.locator('.ui-chat-changes').first().waitFor({ timeout: 15000 })
      await page
        .locator('.ui-chat-changes')
        .first()
        .evaluate((el) => {
          el.open = true
        })
      await page.evaluate(() => document.fonts.ready)
      await page.locator('.ui-chat-transcript').evaluate((el) => {
        el.scrollTop = el.scrollHeight
      })
      mkdirSync(out, { recursive: true })
      await page.screenshot({ path: join(out, `${lang}-${size}.png`) })
      await page.close()
    }
  }
} finally {
  await browser.close()
  await server.close()
}
