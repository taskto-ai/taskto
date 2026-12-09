import { mkdirSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium } from 'playwright'
import { createServer } from 'vite'

const web = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const output = resolve(process.argv[2] ?? '/tmp/taskto-1113-captures')
mkdirSync(output, { recursive: true })
const server = await createServer({
  root: web,
  configFile: join(web, 'vite.config.ts'),
  server: { port: 0, host: '127.0.0.1' },
  logLevel: 'error',
})
await server.listen()
const browser = await chromium.launch()
try {
  for (const [lang, take, done, stop] of [
    ['en', 'Take over', 'Done', 'Stop'],
    ['pt-BR', 'Assumir', 'Pronto', 'Parar'],
  ]) {
    for (const [size, viewport] of [
      ['desktop', { width: 1440, height: 900 }],
      ['phone', { width: 390, height: 844 }],
    ]) {
      const page = await browser.newPage({ viewport })
      await page.goto(`${server.resolvedUrls.local[0]}e2e/conversation/index.html?s=browser&lang=${lang}`)
      await page.getByRole('button', { name: take, exact: true }).first().waitFor()
      await page.getByRole('button', { name: take, exact: true }).first().click()
      await page.getByRole('button', { name: done, exact: true }).click()
      await page.screenshot({ path: join(output, `${lang}-${size}-reply.png`) })
      await page.getByRole('button', { name: stop, exact: true }).click()
      await page.getByRole('alertdialog').waitFor()
      await page.screenshot({ path: join(output, `${lang}-${size}-stop.png`) })
      await page.close()
    }
  }
} finally {
  await browser.close()
  await server.close()
}
