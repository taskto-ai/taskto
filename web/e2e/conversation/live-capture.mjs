import { mkdirSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium } from 'playwright'
import { createServer } from 'vite'

const web = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const out = resolve(process.argv[2] ?? join(web, 'screens/live-states'))
const scenarios = (
  process.argv[3] ??
  'tool-states,retries,retrying,retried-ok,stopped,dictation-nospeech,dictation-downloading,dictation-fail'
).split(',')
const sizes = { desktop: [1440, 900], phone: [390, 844] }
const server = await createServer({
  root: web,
  configFile: join(web, 'vite.config.ts'),
  server: { port: 0, host: '127.0.0.1', fs: { strict: false } },
  logLevel: 'error',
})
await server.listen()
const browser = await chromium.launch({
  args: ['--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream'],
})
try {
  for (const [size, [width, height]] of Object.entries(sizes)) {
    for (const theme of ['light', 'dark']) {
      const context = await browser.newContext({
        viewport: { width, height },
        colorScheme: theme,
        permissions: ['microphone'],
      })
      for (const s of scenarios) {
        const page = await context.newPage()
        await page.goto(`${server.resolvedUrls.local[0]}e2e/conversation/index.html?s=${s}`)
        await page.waitForSelector('[aria-label="Conversations"]', { state: 'attached', timeout: 15000 })
        await page.waitForTimeout(1200)
        if (s === 'dictation-consent') {
          await page.getByRole('button', { name: 'Dictate into the message box' }).click()
          await page.waitForTimeout(600)
        } else if (s === 'dictation-preparing') {
          await page.getByRole('button', { name: 'Dictate into the message box' }).click()
          await page.getByRole('button', { name: 'Stop dictation' }).waitFor()
          await page.waitForTimeout(1200)
        } else if (s.startsWith('dictation')) {
          await page.getByRole('button', { name: 'Dictate into the message box' }).click()
          await page.waitForTimeout(1200)
          await page.getByRole('button', { name: 'Stop dictation' }).click()
          await page.waitForTimeout(800)
        }
        await page.evaluate(() => document.fonts.ready)
        await page.locator('.ui-chat-transcript').evaluate((el) => {
          el.scrollTop = el.scrollHeight
        })
        const file = join(out, `${size}-${theme}`, `${s}.png`)
        mkdirSync(dirname(file), { recursive: true })
        await page.screenshot({ path: file })
        console.log(file)
        await page.close()
      }
      await context.close()
    }
  }
} finally {
  await browser.close()
  await server.close()
}
