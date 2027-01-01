import assert from 'node:assert/strict'
import { focusOn, scenario, setUp, TOUCH_TARGET } from '../support.mjs'

const meta = {
  id: 1,
  workspace_id: 1,
  title: 'Plans',
  archived_at: null,
  created_at: '2026-12-06T10:00:00.000Z',
  updated_at: '2026-12-06T10:00:00.000Z',
  cli_permissions: 'ask',
  origin: null,
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
}

const gate = () => {
  let open
  const opened = new Promise((resolve) => {
    open = resolve
  })
  return { open, opened }
}

async function openChat({ page, server }, { width, height = 900 }) {
  await page.addInitScript(() => {
    window.microphones = []
    window.allowMicrophone = () => {}
    const allowed = new Promise((resolve) => {
      window.allowMicrophone = resolve
    })
    navigator.mediaDevices.getUserMedia = async () => {
      await allowed
      const audio = new AudioContext()
      await audio.resume()
      const tone = audio.createOscillator()
      const gain = audio.createGain()
      gain.gain.value = 0
      const out = audio.createMediaStreamDestination()
      tone.connect(gain).connect(out)
      tone.start()
      window.microphones.push({
        speak: (volume) => {
          gain.gain.value = volume
        },
        live: () => out.stream.getTracks().some((track) => track.readyState === 'live'),
      })
      return out.stream
    }
  })
  await setUp({ page, server })
  const base = /\/api\/workspaces\/1\/conversations\/1/.source
  const json = (path, body) => page.route(new RegExp(`${base}${path}$`), (route) => route.fulfill({ json: body }))
  await json('', meta)
  await json('/members', { members: [] })
  await json('/model', { provider: '', model_id: '' })
  await json('/cli-permissions', { requests: [] })
  await page.route(new RegExp(`${base}/events$`), (route) =>
    route.fulfill({
      status: 200,
      headers: { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-store' },
      body: `data: ${JSON.stringify({ type: 'value', value: { entries: [], docs: { 'pi.live': {} } } })}\n\n`,
    }),
  )
  await page.route('**/api/workspaces/1/dictation', (route) =>
    route.fulfill({ json: { engine: 'local', max_seconds: 600 } }),
  )
  await page.route('**/api/workspaces/1/dictation/warm', (route) => route.fulfill({ json: {} }))
  const reply = gate()
  await page.route('**/api/workspaces/1/dictation/transcriptions', async (route) => {
    await reply.opened
    await route.fulfill({ json: { text: 'and book the room', engine: 'local' } }).catch(() => {})
  })
  await page.setViewportSize({ width, height })
  await page.goto('/w/1/conversations/1')
  const box = page.getByRole('textbox', { name: 'Message' }).or(page.getByRole('combobox', { name: 'Message' }))
  await box.fill('Plan the offsite')
  return { box, panel: page.getByRole('group', { name: 'Dictation' }), reply }
}

const tallest = (page) =>
  page
    .locator('.ui-voice-level > span')
    .evaluateAll((bars) => Math.max(...bars.map((bar) => bar.getBoundingClientRect().height)))

async function covers(page, panel, width) {
  const [over, card] = [await panel.boundingBox(), await page.locator('.ui-chat-box').boundingBox()]
  assert.ok(over && card)
  assert.ok(Math.abs(over.x - card.x) < 3 && Math.abs(over.width - card.width) < 5, 'it is as wide as the box')
  assert.ok(Math.abs(over.y - card.y) < 3 && Math.abs(over.height - card.height) < 5, 'it is as tall as the box')
  assert.ok(over.x >= 0 && over.x + over.width <= width, 'it is inside the screen')
  const cut = await panel.evaluate((el) => el.scrollWidth - el.clientWidth)
  assert.ok(cut <= 0, 'nothing in it is cut')
  return card.height
}

for (const width of [1280, 390]) {
  scenario(
    `dictation covers the message box from the press to the text, ${width} px`,
    async (s) => {
      const { page } = s
      const { box, panel, reply } = await openChat(s, { width })
      await page.getByRole('button', { name: 'Dictate into the message box' }).click()
      await panel.getByText('Starting the microphone…').waitFor()
      await focusOn(panel)
      const starting = await covers(page, panel, width)
      assert.equal(await panel.getByText('Listening').count(), 0)

      await page.evaluate(() => window.allowMicrophone())
      const finish = panel.getByRole('button', { name: 'Turn into text' })
      await finish.waitFor()
      assert.equal(await covers(page, panel, width), starting, 'the box keeps its height while it listens')
      await page.waitForTimeout(400)
      const silent = await tallest(page)
      await page.evaluate(() => window.microphones[0].speak(0.5))
      await page.waitForFunction(
        (low) =>
          [...document.querySelectorAll('.ui-voice-level > span')].some(
            (bar) => bar.getBoundingClientRect().height > low * 4,
          ),
        silent,
      )
      for (let n = 0; n < 12; n++) {
        await page.keyboard.press('Tab')
        assert.ok(
          await page.evaluate(() => !document.activeElement?.closest('.ui-chat-box')),
          'Tab never reaches what is covered',
        )
      }
      if (width === 390) {
        for (const button of await panel.getByRole('button').all()) {
          const size = await button.boundingBox()
          assert.ok(size && size.height >= TOUCH_TARGET, 'its buttons are touch targets')
        }
      }

      await finish.click()
      await panel.getByText('Turning speech into text…').waitFor()
      assert.equal(await covers(page, panel, width), starting, 'the box keeps its height while it works')
      assert.equal(await page.evaluate(() => window.microphones[0].live()), false)
      assert.equal(await box.inputValue(), 'Plan the offsite')
      reply.open()
      await panel.waitFor({ state: 'detached' })
      assert.equal(await box.inputValue(), 'Plan the offsite and book the room')
      await focusOn(box)
    },
    { touch: width === 390 },
  )
}

scenario('Escape leaves dictation with the text as it was, also before the microphone opens', async (s) => {
  const { page } = s
  const { box, panel } = await openChat(s, { width: 1280 })
  const mic = page.getByRole('button', { name: 'Dictate into the message box' })
  await mic.click()
  await panel.waitFor()
  await page.keyboard.press('Escape')
  await panel.waitFor({ state: 'detached' })
  await focusOn(box)
  await page.evaluate(() => window.allowMicrophone())
  await page.waitForFunction(() => window.microphones.length === 1 && !window.microphones[0].live())
  assert.equal(await panel.count(), 0)

  await mic.click()
  await panel.getByText('Listening').waitFor()
  await page.waitForTimeout(300)
  await page.keyboard.press('Enter')
  await panel.getByText('Turning speech into text…').waitFor()
  await page.keyboard.press('Escape')
  await panel.waitFor({ state: 'detached' })
  await focusOn(box)
  assert.equal(await box.inputValue(), 'Plan the offsite')
})
