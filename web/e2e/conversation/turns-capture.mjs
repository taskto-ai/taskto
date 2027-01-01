import { mkdirSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium } from 'playwright'
import { createServer } from 'vite'

const web = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const out = resolve(process.argv[2] ?? join(web, 'screens/turns'))
const server = await createServer({
  root: web,
  configFile: join(web, 'vite.config.ts'),
  server: { port: 0, host: '127.0.0.1', fs: { strict: false } },
  logLevel: 'error',
})
await server.listen()
const browser = await chromium.launch()
const sizes = { desktop: { width: 1280, height: 800 }, phone: { width: 390, height: 844 } }
const shots = {
  running: ['turn-live'],
  finished: ['turn'],
  open: ['turn', 'lines'],
  'open-step': ['turn', 'step'],
  coding: ['steps', 'lines'],
  permission: ['cli'],
  reader: ['turn-reader', 'lines'],
}
const themes = ['light', 'dark']
const langs = ['en', 'pt-BR']
const jobs = Object.entries(shots).flatMap(([name, [scenario, opens]]) =>
  themes.flatMap((colorScheme) =>
    langs.flatMap((lang) => Object.keys(sizes).map((size) => ({ name, scenario, opens, colorScheme, lang, size }))),
  ),
)

async function shoot({ name, scenario, opens, colorScheme, lang, size }) {
  const page = await browser.newPage({ viewport: sizes[size], colorScheme, hasTouch: size === 'phone' })
  await page.goto(`${server.resolvedUrls.local[0]}e2e/conversation/index.html?s=${scenario}&lang=${lang}`)
  await page.locator('.ui-chat-tool, .ui-chat-steps-group').first().waitFor({ timeout: 60_000 })
  if (scenario === 'cli') await page.locator('.ui-chat-question').waitFor()
  await page.evaluate(() => document.fonts.ready)
  if (opens) await page.locator('.ui-chat-column .ui-disclosure-button').first().click()
  if (opens === 'step') await page.locator('.ui-chat-tool .ui-disclosure-button').nth(1).click()
  await page.mouse.move(0, 0)
  const wide = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
  if (wide > 0) throw new Error(`${name}: the page scrolls sideways by ${wide}px`)
  await page.screenshot({ path: join(out, `${name}-${colorScheme}-${lang}-${size}.png`), animations: 'disabled' })
  await page.close()
}

mkdirSync(out, { recursive: true })
try {
  await shoot(jobs[0])
  const waiting = jobs.slice(1)
  await Promise.all(
    Array.from({ length: 4 }, async () => {
      for (let job = waiting.shift(); job; job = waiting.shift()) await shoot(job)
    }),
  )
} finally {
  await browser.close()
  await server.close()
}
