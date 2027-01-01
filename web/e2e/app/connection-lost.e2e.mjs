import assert from 'node:assert/strict'
import { api, scenario, setUp } from '../support.mjs'

const conversation = {
  id: 1,
  workspace_id: 1,
  title: 'Plans',
  archived_at: null,
  created_at: '2026-11-18T10:00:00.000Z',
  updated_at: '2026-11-18T10:00:00.000Z',
  cli_permissions: 'ask',
  origin: null,
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
}

const entries = Array.from({ length: 12 }, (_, i) =>
  i % 2 === 0
    ? { id: i + 1, kind: 'pi.user', model: [{ role: 'user', content: `Question ${i / 2 + 1}` }] }
    : {
        id: i + 1,
        kind: 'pi.assistant',
        model: [{ role: 'assistant', content: [{ type: 'text', text: 'The week starts on Monday. '.repeat(12) }] }],
      },
)

const WORDS = {
  en: { lost: 'Reconnecting…', safe: 'Nothing is lost.' },
  'pt-BR': { lost: 'Reconectando…', safe: 'Nada se perde.' },
}

const NOTICE_MS = 2500

async function open(s, locale) {
  const { page, context } = s
  await setUp(s)
  await api(context, 'PATCH', '/api/me', { locale })
  await page.addInitScript(
    (value) => {
      const Real = window.EventSource
      const live = new Set()
      window.EventSource = function EventSource(url, init) {
        if (!String(url).endsWith('/conversations/1/events')) return new Real(url, init)
        const source = { readyState: 0, close: () => live.delete(source) }
        live.add(source)
        setTimeout(() => {
          source.readyState = 1
          source.onopen?.(new Event('open'))
          source.onmessage?.({ data: JSON.stringify({ type: 'value', value }) })
        }, 0)
        return source
      }
      window.__drop = () => {
        for (const source of live) {
          source.readyState = 0
          source.onerror?.(new Event('error'))
        }
      }
      window.__restore = () => {
        for (const source of live) {
          source.readyState = 1
          source.onopen?.(new Event('open'))
        }
      }
    },
    { entries, docs: { 'pi.live': {} } },
  )
  await page.route(/\/api\/workspaces\/1\/conversations\/1$/, (route) => route.fulfill({ json: conversation }))
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/members$/, (route) =>
    route.fulfill({ json: { members: [] } }),
  )
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/model$/, (route) =>
    route.fulfill({ json: { provider: 'script', model_id: 'a-model' } }),
  )
}

async function show(page, { width, height, keyboard }) {
  await page.setViewportSize({ width, height })
  await page.goto('/w/1/conversations/1')
  await page.getByText('Question 6').waitFor()
  await page.locator('.ui-chat-input').fill('A message')
  if (keyboard) {
    await page.evaluate((visible) => {
      const root = document.documentElement
      root.dataset.keyboard = 'open'
      root.style.setProperty('--tt-viewport-h', `${visible}px`)
      root.style.setProperty('--tt-viewport-top', '0px')
    }, keyboard)
  }
  await page.evaluate(() => document.fonts.ready)
  await page.waitForTimeout(300)
}

const reading = (page) =>
  page.evaluate(() => {
    const transcript = document.querySelector('.ui-chat-transcript')
    const send = document.querySelector('.ui-chat-send').getBoundingClientRect()
    return {
      height: transcript.getBoundingClientRect().height,
      top: transcript.getBoundingClientRect().top,
      scrolled: transcript.scrollTop,
      send: [send.top, send.bottom],
    }
  })

const lineOf = (line) =>
  line.evaluate((el) => {
    const box = el.getBoundingClientRect()
    const chat = el.closest('.ui-chat').getBoundingClientRect()
    const range = document.createRange()
    range.selectNodeContents(el)
    const text = range.getBoundingClientRect()
    return {
      inside: box.top >= 0 && box.left >= chat.left && box.right <= chat.right && text.width <= box.width,
      height: box.height,
      clipped: el.scrollWidth > el.clientWidth || el.scrollHeight > el.clientHeight,
      covers: box.bottom - document.querySelector('.ui-chat-transcript').getBoundingClientRect().top,
    }
  })

async function staysReadable(page, locale, size) {
  const name = JSON.stringify(size)
  const line = page.locator('.ui-chat-stream-line')
  for (const place of ['the end', 'the middle']) {
    if (place === 'the middle') {
      await page.locator('.ui-chat-transcript').evaluate((el) => {
        el.scrollTop = (el.scrollHeight - el.clientHeight) / 2
      })
      await page.waitForTimeout(100)
    }
    const before = await reading(page)
    assert.ok(before.height > 0, `${name}: the transcript is on screen`)
    await page.evaluate(() => window.__drop())
    await line.waitFor()
    assert.deepEqual(await reading(page), before, `${name}, at ${place}: the line moves nothing when it comes`)
    assert.equal(await page.getByText(WORDS[locale].lost).count(), 1, `${name}: it is said once`)
    assert.ok((await line.innerText()).includes(WORDS[locale].safe))
    const shown = await lineOf(line)
    assert.ok(shown.inside && !shown.clipped, `${name}: the line is whole: ${JSON.stringify(shown)}`)
    assert.ok(shown.height <= 28, `${name}: the line is ${shown.height}px high`)
    assert.ok(shown.covers <= (size.keyboard ? 28 : 16), `${name}: it covers ${shown.covers}px of the transcript`)
    const visible = size.keyboard ?? size.height
    assert.ok(before.send[0] >= 0 && before.send[1] <= visible, `${name}: Send is at ${before.send} of ${visible}px`)
    await page.evaluate(() => window.__restore())
    await line.waitFor({ state: 'detached' })
    assert.deepEqual(await reading(page), before, `${name}, at ${place}: the line moves nothing when it goes`)
  }
}

for (const locale of ['en', 'pt-BR']) {
  scenario(
    `on a phone a lost connection is one line over the chat, also above the keyboard, ${locale}`,
    async (s) => {
      await open(s, locale)
      for (const size of [
        { width: 844, height: 390 },
        { width: 844, height: 360 },
        { width: 844, height: 390, keyboard: 170 },
        { width: 320, height: 640 },
        { width: 390, height: 844 },
      ]) {
        await show(s.page, size)
        await staysReadable(s.page, locale, size)
      }
    },
    { touch: true, contextOptions: { isMobile: true } },
  )

  scenario(`in a window a lost connection is one line over the chat, ${locale}`, async (s) => {
    await open(s, locale)
    for (const size of [
      { width: 844, height: 390 },
      { width: 1440, height: 900 },
    ]) {
      await show(s.page, size)
      await staysReadable(s.page, locale, size)
    }
  })
}

scenario('a connection that drops for a moment says nothing', async (s) => {
  const { page } = s
  await open(s, 'en')
  await show(page, { width: 844, height: 390 })
  const before = await reading(page)
  await page.evaluate(() => {
    window.__said = 0
    new MutationObserver(() => window.__said++).observe(document.querySelector('.ui-chat-stream'), {
      childList: true,
      subtree: true,
    })
    window.__drop()
  })
  await page.waitForTimeout(NOTICE_MS / 2)
  assert.deepEqual(await reading(page), before)
  await page.evaluate(() => window.__restore())
  await page.waitForTimeout(NOTICE_MS)
  assert.equal(await page.evaluate(() => window.__said), 0)
  assert.deepEqual(await reading(page), before)
})
