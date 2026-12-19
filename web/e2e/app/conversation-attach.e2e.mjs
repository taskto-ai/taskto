import assert from 'node:assert/strict'
import { scenario, setUp } from '../support.mjs'

const meta = {
  id: 1,
  workspace_id: 1,
  title: 'Plans',
  archived_at: null,
  created_at: '2026-12-14T10:00:00.000Z',
  updated_at: '2026-12-14T10:00:00.000Z',
  cli_permissions: 'ask',
  origin: null,
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
}

const GAP = 8

const START = Date.parse('2026-12-14T10:00:00.000Z')

const asked = (id, text) => ({ id, kind: 'pi.user', model: [{ role: 'user', content: text, timestamp: START }] })
const answered = (id, text) => ({
  id,
  kind: 'pi.assistant',
  model: [{ role: 'assistant', content: [{ type: 'text', text }], stopReason: 'stop', timestamp: START + 5000 }],
})
const turn = {
  first_entry: 1,
  last_entry: 2,
  started_at: new Date(START).toISOString(),
  ended_at: new Date(START + 9000).toISOString(),
  duration_ms: 9000,
  input_tokens: 120,
  output_tokens: 340,
  cache_read_tokens: 0,
  cache_write_tokens: 0,
}
const idle = {
  entries: [asked(1, 'Write the launch plan'), answered(2, 'Done.')],
  turns: [turn],
  docs: { 'pi.live': {} },
}
const streaming = {
  entries: [asked(1, 'Write the launch plan')],
  turns: [],
  docs: {
    'pi.live': {
      run: { taskId: 3 },
      generation: {
        message: { role: 'assistant', content: [{ type: 'text', text: 'Working on it' }], timestamp: START + 5000 },
      },
    },
  },
}

async function open(s, { width }) {
  const { page } = s
  await setUp(s)
  await page.setViewportSize({ width, height: 800 })
  await page.addInitScript(() => {
    const Real = window.EventSource
    const live = []
    class Fake {
      constructor(url) {
        this.url = url
        this.readyState = 1
        live.push(this)
        setTimeout(() => this.onopen?.(new Event('open')), 0)
      }
      close() {
        this.readyState = 2
      }
    }
    window.EventSource = new Proxy(Real, {
      construct: (target, [url, init]) =>
        String(url).includes('/conversations/1/events') ? new Fake(url) : new target(url, init),
    })
    window.__emit = (value) => {
      for (const source of live) source.onmessage?.({ data: JSON.stringify({ type: 'value', value }) })
    }
  })
  await page.route(/\/api\/workspaces\/1\/conversations\/1$/, (route) => route.fulfill({ json: meta }))
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/members$/, (route) =>
    route.fulfill({ json: { members: [] } }),
  )
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/entries/, (route) =>
    route.fulfill({ json: { entries: [], turns: [turn] } }),
  )
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/model$/, (route) =>
    route.fulfill({ json: { provider: 'script', model_id: 'a-model' } }),
  )
  await page.goto('/w/1/conversations/1')
  await page.locator('.ui-chat-box').waitFor()
  await page.waitForFunction(() => typeof window.__emit === 'function')
  await page.waitForFunction(
    () => document.querySelector('.ui-chat-attach-button')?.getAttribute('aria-disabled') === null,
  )
  return {
    emit: async (value) => {
      await page.evaluate((v) => window.__emit(v), value)
      await page.waitForTimeout(120)
    },
  }
}

const files = (n, prefix = 'file') =>
  Array.from({ length: n }, (_, i) => ({
    name: `${prefix}-${i + 1}.txt`,
    mimeType: 'text/plain',
    buffer: Buffer.from(`${prefix} ${i + 1}`),
  }))

const sizes = (page) =>
  page.evaluate(() => {
    const height = (selector) => document.querySelector(selector)?.getBoundingClientRect().height ?? 0
    return {
      box: Math.round(height('.ui-chat-box')),
      attach: Math.round(height('.ui-chat-attach')),
      top: Math.round(document.querySelector('.ui-chat-box').getBoundingClientRect().top),
    }
  })

async function attach(page, count, prefix) {
  await page.locator('.ui-chat-box input[type="file"]').setInputFiles(files(count, prefix))
  await page.waitForFunction(
    (n) => document.querySelectorAll('.ui-chat-attach-item[data-status="done"]').length === n,
    count,
  )
}

for (const [width, touch] of [
  [390, true],
  [1440, false],
]) {
  scenario(
    `attaching files adds one short line once and the chip row, never a paragraph, at ${width}px`,
    async (s) => {
      const { page } = s
      await open(s, { width })
      const empty = await sizes(page)

      await attach(page, 1, 'first')
      const noted = await sizes(page)
      const lines = await page.locator('.ui-chat-attach p').allInnerTexts()
      assert.deepEqual(lines, ['Saved in My files under Chat uploads.'])
      assert.equal(await page.locator('.ui-chat-attach details').count(), 0)
      const text = await page.locator('.ui-chat-attach').innerText()
      assert.doesNotMatch(text, /quota|What the agent can read|Up to 10/)
      assert.ok(noted.box - empty.box <= 100, `the box grew by ${noted.box - empty.box}px for one file`)

      await page.getByRole('button', { name: 'Remove first-1.txt' }).click()
      await page.waitForFunction(() => document.querySelectorAll('.ui-chat-attach-item').length === 0)
      assert.equal((await sizes(page)).box, empty.box, 'the box did not return to its height')

      await attach(page, 1, 'second')
      const quiet = await sizes(page)
      assert.equal(await page.locator('.ui-chat-attach p').count(), 0, 'the line came a second time')
      const growth = quiet.box - empty.box
      assert.ok(growth <= quiet.attach + GAP, `the box grew by ${growth}px, more than the chip row's ${quiet.attach}px`)
      assert.ok(noted.box > quiet.box, 'the first time has the line, the next time does not')

      await page.getByRole('button', { name: 'Remove second-1.txt' }).click()
      await attach(page, 5, 'five')
      const five = await sizes(page)
      assert.ok(
        five.box - empty.box <= five.attach + GAP,
        `five files grew the box by ${five.box - empty.box}px, more than the chips' ${five.attach}px`,
      )
      assert.equal(await page.locator('.ui-chat-attach p').count(), 0)
      await page.reload()
      await page.locator('.ui-chat-box').waitFor()
      assert.equal(await page.locator('.ui-chat-attach p').count(), 0, 'the line came back after a reload')
    },
    { touch },
  )
}

scenario(
  'the rules stay one press away from the chip row: where files go, quota, deletion, sharing, owner, the limit of ten and what the agent reads',
  async (s) => {
    const { page } = s
    await open(s, { width: 390 })
    await attach(page, 1, 'rules')
    const about = page.getByRole('button', { name: 'About attached files' })
    const target = await about.boundingBox()
    assert.ok(target.height >= 44 && target.width >= 44, `the info button is ${target.width}x${target.height}`)
    const row = await page.locator('.ui-chat-attach-row').boundingBox()
    assert.ok(
      target.y >= row.y - 1 && target.y + target.height <= row.y + row.height + 1,
      'the button left the chip row',
    )
    await about.click()
    const dialog = page.getByRole('dialog', { name: 'Attached files' })
    const text = await dialog.innerText()
    for (const rule of [
      /saved in My files, under Chat uploads/,
      /count against your quota and stay if the conversation is deleted/,
      /Attaching a file stops you sharing the conversation/,
      /Only the conversation’s owner can attach files/,
      /Up to 10 files per message/,
      /The agent reads supported text, Office, PDF and image files/,
    ]) {
      assert.match(text, rule)
    }
    const box = await dialog.boundingBox()
    assert.ok(box.x >= 0 && box.x + box.width <= 390, 'the dialog is wider than the screen')
    await page.keyboard.press('Escape')
    await dialog.waitFor({ state: 'detached' })
    assert.equal(await page.evaluate(() => document.activeElement?.getAttribute('aria-label')), 'About attached files')
  },
  { touch: true },
)

for (const [width, touch] of [
  [320, true],
  [390, true],
  [1440, false],
]) {
  scenario(
    `with files attached the message box keeps its height and place while the agent works, at ${width}px`,
    async (s) => {
      const { page } = s
      const feed = await open(s, { width })
      await feed.emit(idle)
      await attach(page, 2, 'steady')
      const rest = await sizes(page)
      await feed.emit(streaming)
      await page.getByRole('button', { name: 'Stop' }).waitFor()
      assert.deepEqual(await sizes(page), rest)
      await feed.emit(idle)
      assert.deepEqual(await sizes(page), rest)
    },
    { touch },
  )
}
