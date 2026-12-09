import { mkdirSync } from 'node:fs'
import { resolve } from 'node:path'
import { chromium } from 'playwright'
import { createServer } from 'vite'

const out = resolve(process.argv[2] ?? '/tmp/taskto-browser-copy')
mkdirSync(out, { recursive: true })
const server = await createServer({
  root: resolve('web'),
  configFile: resolve('web/vite.config.ts'),
  server: { port: 0, host: '127.0.0.1' },
  logLevel: 'error',
})
await server.listen()
const browser = await chromium.launch()
try {
  const page = await browser.newPage({ viewport: { width: 620, height: 900 } })
  for (const state of ['server', 'computer', 'routed']) {
    await page.goto(
      `${server.resolvedUrls.local[0]}e2e/browser-copy/index.html${state === 'server' ? '' : `?${state}`}`,
    )
    await page.getByLabel('Where the browser runs').waitFor()
    await page.evaluate(() => document.fonts.ready)
    await page.screenshot({ path: `${out}/${state}.png` })
  }
  await page.setViewportSize({ width: 320, height: 900 })
  await page.goto(`${server.resolvedUrls.local[0]}e2e/browser-copy/index.html?routed`)
  await page.getByLabel('Where the browser runs').waitFor()
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  )
  if (overflow > 0) throw new Error(`the panel overflows a 320px screen by ${overflow}px`)
  await page.screenshot({ path: `${out}/narrow.png` })
} finally {
  await browser.close()
  await server.close()
}
