import assert from 'node:assert/strict'
import { mkdir } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium } from 'playwright'
import { createServer } from 'vite'

const web = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const out = resolve(process.argv[2] ?? join(tmpdir(), 'taskto-voice-captures'))
const words = {
  en: { open: 'Talk to the agent', record: 'Record voice message', finish: 'Finish recording', send: 'Send message' },
  'pt-BR': {
    open: 'Conversar por voz com o agente',
    record: 'Gravar mensagem de voz',
    finish: 'Concluir gravação',
    send: 'Enviar mensagem',
  },
}
const server = await createServer({
  root: web,
  configFile: resolve(web, 'vite.config.ts'),
  server: { port: 0, host: '127.0.0.1' },
  logLevel: 'error',
})
await server.listen()
const browser = await chromium.launch({
  args: ['--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream'],
})
let failed = 0
try {
  await mkdir(out, { recursive: true })
  for (const lang of ['en', 'pt-BR']) {
    const w = words[lang]
    for (const [size, width, height] of [
      ['desktop', 1440, 900],
      ['phone', 390, 844],
    ]) {
      for (const theme of ['light', 'dark']) {
        for (const scenario of ['chat', 'cli']) {
          const context = await browser.newContext({
            viewport: { width, height },
            colorScheme: theme,
            hasTouch: size === 'phone',
            isMobile: size === 'phone',
            permissions: ['microphone'],
          })
          const page = await context.newPage()
          const name = `${lang}-${size}-${theme}-${scenario}`
          try {
            await page.goto(
              `${server.resolvedUrls.local[0]}e2e/conversation/index.html?s=${scenario}&lang=${lang}&voice=1`,
            )
            await page.getByRole('button', { name: w.open }).click()
            const panel = page.getByRole('region', { name: w.open })
            await panel.waitFor()
            const inNotices = await panel.evaluate((el) => el.closest('.ui-chat-notices') !== null)
            assert.equal(inNotices, false, 'the voice panel is in the pinned notices box')
            const above = await panel.evaluate((el) => {
              const box = document.querySelector('.ui-chat-box')
              return Boolean(box && el.compareDocumentPosition(box) & Node.DOCUMENT_POSITION_FOLLOWING)
            })
            assert.ok(above, 'the voice panel is not above the message box')
            const window = await page.evaluate(() => ({ h: innerHeight, s: document.documentElement.scrollHeight }))
            assert.ok(window.s <= window.h, `the page grew to ${window.s}px in a ${window.h}px window`)
            await page.screenshot({ path: `${out}/${name}-1-idle.png`, animations: 'disabled' })
            if (scenario === 'cli') {
              await page
                .getByRole('region', { name: /Claude Code|permission|autoriza/i })
                .first()
                .waitFor()
              await page.screenshot({ path: `${out}/${name}-paused.png`, animations: 'disabled' })
              await context.close()
              continue
            }
            await panel.getByRole('button', { name: w.record }).click()
            const clock = panel.getByRole('timer')
            await clock.waitFor()
            await page.waitForFunction(() =>
              /^0:0[1-9]/.test(document.querySelector('[role=timer]')?.textContent ?? ''),
            )
            await page.screenshot({ path: `${out}/${name}-2-listening.png`, animations: 'disabled' })
            await panel.getByRole('button', { name: w.finish }).click()
            await panel.getByRole('button', { name: w.send }).waitFor()
            await page.screenshot({ path: `${out}/${name}-3-confirm.png`, animations: 'disabled' })
            const send = await panel.getByRole('button', { name: w.send }).boundingBox()
            assert.ok(send && send.y + send.height <= height, 'Send message is below the window')
          } catch (e) {
            failed++
            console.error(`${name}: ${e.message}`)
          }
          await context.close()
        }
      }
    }
  }
} finally {
  await browser.close()
  await server.close()
}
if (failed) process.exit(1)
