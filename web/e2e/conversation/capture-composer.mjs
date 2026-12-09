import { mkdir } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium } from 'playwright'
import { createServer } from 'vite'

const web = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const out = resolve(process.argv[2] ?? join(tmpdir(), 'taskto-composer-captures'))
const server = await createServer({
  root: web,
  configFile: resolve(web, 'vite.config.ts'),
  server: { port: 0, host: '127.0.0.1' },
  logLevel: 'error',
})
await server.listen()
const browser = await chromium.launch()
try {
  await mkdir(out, { recursive: true })
  for (const lang of ['en', 'pt-BR']) {
    for (const [size, width, height] of [
      ['desktop', 1440, 900],
      ['phone', 390, 844],
    ]) {
      const page = await browser.newPage({ viewport: { width, height } })
      await page.goto(`${server.resolvedUrls.local[0]}e2e/conversation/index.html?s=chat&lang=${lang}`)
      const attach = page.locator('input[type=file]')
      await attach.waitFor({ state: 'attached' })
      await page.waitForTimeout(500)
      await attach.setInputFiles({
        name: 'report.pdf',
        mimeType: 'application/pdf',
        buffer: Buffer.from('%PDF synthetic'),
      })
      await page.getByText('report.pdf', { exact: true }).waitFor()
      await page.screenshot({ path: `${out}/${lang}-${size}-attachment.png`, animations: 'disabled' })
      await page
        .getByRole('button', { name: lang === 'en' ? 'Talk to the agent' : 'Conversar por voz com o agente' })
        .click()
      await page
        .getByRole('region', { name: lang === 'en' ? 'Talk to the agent' : 'Conversar por voz com o agente' })
        .waitFor()
      await page.screenshot({ path: `${out}/${lang}-${size}-voice.png`, animations: 'disabled' })
      await page.close()
    }
  }
} finally {
  await browser.close()
  await server.close()
}
