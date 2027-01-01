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

const START = Date.parse('2026-12-14T10:00:00.000Z')

const words = (n) => Array.from({ length: n }, (_, i) => `word${i}`).join(' ')
const paragraphs = (n) => Array.from({ length: n }, (_, i) => `Paragraph ${i + 1}. ${words(40)}`).join('\n\n')

const asked = (id, text) => ({
  id,
  kind: 'pi.user',
  model: [{ role: 'user', content: text, timestamp: START }],
})
const answered = (id, text) => ({
  id,
  kind: 'pi.assistant',
  model: [{ role: 'assistant', content: [{ type: 'text', text }], stopReason: 'stop', timestamp: START + 5000 }],
})
const turn = (first, last) => ({
  first_entry: first,
  last_entry: last,
  started_at: new Date(START).toISOString(),
  ended_at: new Date(START + 9000).toISOString(),
  duration_ms: 9000,
  input_tokens: 120,
  output_tokens: 340,
  cache_read_tokens: 0,
  cache_write_tokens: 0,
})

const idle = (reply) => ({
  entries: [asked(1, 'Write the launch plan'), answered(2, reply)],
  turns: [turn(1, 2)],
  docs: { 'pi.live': {} },
})
const streaming = (partial) => ({
  entries: [asked(1, 'Write the launch plan')],
  turns: [],
  docs: {
    'pi.live': {
      run: { taskId: 3 },
      generation: {
        message: { role: 'assistant', content: [{ type: 'text', text: partial }], timestamp: START + 5000 },
      },
    },
  },
})

async function open(s, { width, height = 800 }) {
  const { page } = s
  await setUp(s)
  await page.setViewportSize({ width, height })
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
    window.EventSource = function EventSource(url, init) {
      return String(url).includes('/conversations/1/events') ? new Fake(url) : new Real(url, init)
    }
    window.__emit = (value) => {
      for (const source of live) source.onmessage?.({ data: JSON.stringify({ type: 'value', value }) })
    }
  })
  await page.route(/\/api\/workspaces\/1\/conversations\/1$/, (route) => route.fulfill({ json: meta }))
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/entries/, (route) =>
    route.fulfill({ json: { entries: [], turns: [turn(1, 2)] } }),
  )
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/model$/, (route) =>
    route.fulfill({ json: { provider: 'script', model_id: 'a-model' } }),
  )
  await page.goto('/w/1/conversations/1')
  await page.locator('.ui-chat-box').waitFor()
  await page.waitForFunction(() => typeof window.__emit === 'function')
  return {
    emit: async (value) => {
      await page.evaluate((v) => window.__emit(v), value)
      await page.waitForTimeout(120)
    },
  }
}

const scrolledUp = (transcript) =>
  transcript.evaluate(
    (el) =>
      new Promise((resolve) => {
        el.addEventListener('scroll', resolve, { once: true })
        el.scrollTop = 0
      }),
  )

const shape = (page) =>
  page.evaluate(() => {
    const rect = (selector) => document.querySelector(selector)?.getBoundingClientRect()
    const box = rect('.ui-chat-box')
    return {
      box: Math.round(box.height),
      top: Math.round(box.top),
      transcript: Math.round(rect('.ui-chat-transcript').height),
    }
  })

for (const [width, touch] of [
  [320, true],
  [390, true],
  [1440, false],
]) {
  scenario(
    `the message box keeps its height and place while the agent works, at ${width}px`,
    async (s) => {
      const { page } = s
      const feed = await open(s, { width })
      await feed.emit(idle('Done.'))
      const rest = await shape(page)
      await feed.emit(streaming('Working on it'))
      await page.getByRole('button', { name: 'Stop' }).waitFor()
      const working = await shape(page)
      assert.deepEqual(working, rest, `idle ${JSON.stringify(rest)}, working ${JSON.stringify(working)}`)
      const overflow = await page.evaluate(() => {
        const toolbar = document.querySelector('.ui-chat-toolbar').getBoundingClientRect()
        return [...document.querySelectorAll('.ui-chat-toolbar button')]
          .map((b) => b.getBoundingClientRect())
          .filter((r) => r.width > 0 && (r.left < toolbar.left - 1 || r.right > toolbar.right + 1)).length
      })
      assert.equal(overflow, 0, 'a control is outside the message box')
      await feed.emit(idle('Done.'))
      assert.deepEqual(await shape(page), rest)
    },
    { touch },
  )
}

scenario(
  'Send now and Send when done are one menu on Send, each with its explanation, and the box keeps both Stop and Dictate',
  async (s) => {
    const { page } = s
    const feed = await open(s, { width: 390 })
    await feed.emit(streaming('Working on it'))
    await page.getByRole('button', { name: 'Stop' }).waitFor()
    await page.getByRole('button', { name: 'Dictate into the message box' }).waitFor()
    await page.getByRole('combobox', { name: 'Message' }).fill('A change of plan')
    await page.getByRole('button', { name: 'Send', exact: true }).click()
    const items = page.getByRole('menuitem')
    assert.equal(await items.count(), 2)
    assert.match(await items.nth(0).innerText(), /Send now[\s\S]*next step/)
    assert.match(await items.nth(1).innerText(), /Send when done[\s\S]*finished its reply/)
  },
  { touch: true },
)

for (const [width, touch] of [
  [320, true],
  [390, true],
  [1440, false],
]) {
  scenario(
    `a day line is there while the reply streams and nothing above the reply moves when it ends, at ${width}px`,
    async (s) => {
      const { page } = s
      const feed = await open(s, { width, height: 700 })
      await feed.emit(streaming(paragraphs(3)))
      assert.equal(await page.locator('.ui-chat-day').count(), 1, 'the day line waits for the end of the reply')
      const place = () =>
        page.evaluate(() => {
          const top = (el) => Math.round(el.getBoundingClientRect().top)
          const markdown = document.querySelector('.ui-chat-markdown')
          const paragraphs = markdown.querySelectorAll('p')
          return {
            day: top(document.querySelector('.ui-chat-day')),
            question: top(document.querySelector('.ui-chat-msg[data-role="user"]')),
            first: top(paragraphs[0]),
            last: Math.round(paragraphs[paragraphs.length - 1].getBoundingClientRect().bottom),
            end: Math.round(document.querySelector('.ui-chat-transcript').scrollHeight),
          }
        })
      await page.locator('.ui-chat-transcript').evaluate((el) => {
        el.scrollTop = 0
      })
      const first = await place()
      await page.locator('.ui-chat-transcript').evaluate((el) => {
        el.scrollTop = el.scrollHeight
      })
      const before = await page.evaluate(() => {
        const paragraphs = document.querySelectorAll('.ui-chat-markdown p')
        return Math.round(paragraphs[paragraphs.length - 1].getBoundingClientRect().bottom)
      })
      await feed.emit(idle(paragraphs(3)))
      await page.locator('.ui-chat-footer').waitFor()
      await page.locator('.ui-chat-footer-facts:not([data-waiting])').waitFor()
      const after = await page.evaluate(() => {
        const paragraphs = document.querySelectorAll('.ui-chat-markdown p')
        return Math.round(paragraphs[paragraphs.length - 1].getBoundingClientRect().bottom)
      })
      assert.ok(
        Math.abs(after - before) <= 1,
        `the last line moved from ${before}px to ${after}px when the reply ended`,
      )
      assert.equal(await page.locator('.ui-chat-day').count(), 1)
      await page.locator('.ui-chat-transcript').evaluate((el) => {
        el.scrollTop = 0
      })
      const last = await place()
      assert.equal(last.day, first.day)
      assert.equal(last.question, first.question)
      assert.equal(last.first, first.first)
    },
    { touch },
  )
}

for (const [width, touch] of [
  [390, true],
  [1440, false],
]) {
  scenario(
    `a reader who scrolled up gets a New text below button that jumps to the end and goes away, at ${width}px`,
    async (s) => {
      const { page } = s
      const feed = await open(s, { width, height: 700 })
      const transcript = page.locator('.ui-chat-transcript')
      const cue = page.getByRole('button', { name: 'New text below' })
      await feed.emit(streaming(paragraphs(8)))
      assert.equal(await cue.count(), 0, 'a reader who is following sees no button')

      await scrolledUp(transcript)
      await page.waitForTimeout(100)
      assert.equal(await cue.count(), 0, 'scrolling up alone is not new text')

      await feed.emit(streaming(paragraphs(12)))
      await cue.waitFor()
      assert.equal(await transcript.evaluate((el) => el.scrollTop), 0, 'the reader was pulled down')
      assert.equal(await page.getByRole('status').filter({ hasText: 'New text below' }).count(), 1)
      const box = await cue.boundingBox()
      const frame = await transcript.boundingBox()
      assert.ok(box.y + box.height <= frame.y + frame.height + 1, 'the button is below the reading area')
      assert.ok(box.y >= frame.y, 'the button is above the reading area')
      if (touch) assert.ok(box.height >= 44, `the button is ${box.height}px high`)

      await feed.emit(streaming(paragraphs(14)))
      assert.equal(await transcript.evaluate((el) => el.scrollTop), 0, 'the reader was pulled down')

      await page.keyboard.press('Tab')
      await cue.focus()
      await page.keyboard.press('Enter')
      await page.waitForFunction(() => {
        const el = document.querySelector('.ui-chat-transcript')
        return el.scrollHeight - el.scrollTop - el.clientHeight < 2
      })
      assert.equal(await cue.count(), 0, 'the button stays after the reader reached the end')
      assert.equal(
        await page.evaluate(() => document.activeElement?.className),
        'ui-chat-transcript',
        'focus was lost when the button went away',
      )

      await feed.emit(streaming(paragraphs(18)))
      await page.waitForFunction(() => {
        const el = document.querySelector('.ui-chat-transcript')
        return el.scrollHeight - el.scrollTop - el.clientHeight < 2
      })
      assert.equal(await cue.count(), 0, 'following resumed, so no button')
    },
    { touch },
  )
}

scenario(
  'a reply that ended below a reader who scrolled up leaves the button, and reaching the end by scrolling takes it away',
  async (s) => {
    const { page } = s
    const feed = await open(s, { width: 1440, height: 700 })
    const transcript = page.locator('.ui-chat-transcript')
    const cue = page.getByRole('button', { name: 'New text below' })
    await feed.emit(streaming(paragraphs(8)))
    await scrolledUp(transcript)
    await feed.emit(idle(paragraphs(12)))
    await cue.waitFor()
    await transcript.evaluate((el) => {
      el.scrollTop = el.scrollHeight
    })
    await cue.waitFor({ state: 'detached' })
  },
)

scenario('with a short conversation at rest there is no button, and Stop still stops', async (s) => {
  const { page } = s
  const calls = []
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/stop$/, (route) => {
    calls.push(route.request().method())
    return route.fulfill({ status: 204 })
  })
  const feed = await open(s, { width: 1440 })
  await feed.emit(idle('Done.'))
  assert.equal(await page.getByRole('button', { name: 'New text below' }).count(), 0)
  await feed.emit(streaming('Working on it'))
  await page.getByRole('button', { name: 'Stop' }).click()
  await page.waitForTimeout(200)
  assert.deepEqual(calls, ['POST'])
})

scenario('narrowing the window under a reader who scrolled up at rest is not new text', async (s) => {
  const { page } = s
  const feed = await open(s, { width: 1440, height: 700 })
  const transcript = page.locator('.ui-chat-transcript')
  await feed.emit(idle(paragraphs(12)))
  await transcript.evaluate((el) => {
    el.scrollTop = 0
  })
  await page.setViewportSize({ width: 700, height: 700 })
  await page.waitForTimeout(300)
  assert.equal(await page.getByRole('button', { name: 'New text below' }).count(), 0)
  await page.setViewportSize({ width: 1440, height: 700 })
  await page.waitForTimeout(300)
  assert.equal(await page.getByRole('button', { name: 'New text below' }).count(), 0)
})

for (const [home, width] of [
  [true, 1280],
  [false, 320],
]) {
  scenario(
    `@ suggestions keep the message box and Send in place on ${home ? 'Home' : 'a phone conversation'}`,
    async (s) => {
      const { page } = s
      const models = Array.from({ length: home ? 1 : 8 }, (_, i) => ({ id: `model-${i}`, name: `Writer ${i}` }))
      const providers = [{ provider: 'script', scope: 'instance', name: 'Team', models }]
      await page.route('**/api/workspaces/1/models', (route) => route.fulfill({ json: { providers } }))
      if (home) {
        await setUp(s)
        await page.goto('/w/1/home')
      } else {
        const feed = await open(s, { width, height: 568 })
        await feed.emit(idle('Done.'))
      }
      const input = page.getByRole('combobox', { name: 'Message' })
      const send = page.getByRole('button', { name: 'Send', exact: true })
      const box = page.locator('.ui-chat-box')
      const menu = page.getByRole('listbox')
      const geometry = () => Promise.all([box.boundingBox(), input.boundingBox(), send.boundingBox()])
      await input.focus()
      await page.evaluate(() => document.fonts.ready)
      const before = await geometry()
      await input.pressSequentially('@')
      await menu.getByRole('option', { name: 'Team: Writer 0' }).waitFor()
      assert.deepEqual(await geometry(), before)
      const popup = await menu.boundingBox()
      assert.ok(popup.x >= 0 && popup.x + popup.width <= width && popup.width <= 320)
      assert.ok(popup.y >= 0 && popup.y + popup.height <= page.viewportSize().height)
      assert.ok(home ? popup.y > before[0].y + before[0].height : popup.y + popup.height < before[0].y)
      await input.press('Escape')
      await menu.waitFor({ state: 'hidden' })
      assert.deepEqual(await geometry(), before)
      assert.equal(await input.inputValue(), '@')
      await input.fill('')
      await page.getByRole('button', { name: 'Mention a person, agent, document or conversation' }).click()
      await menu.waitFor()
      if (home) {
        await menu.getByRole('option').click()
      } else {
        await input.press('w')
        await input.press('ArrowUp')
        const last = menu.getByRole('option', { name: 'Team: Writer 7', selected: true })
        await last.waitFor()
        const row = await last.boundingBox()
        assert.ok(row.y >= popup.y && row.y + row.height <= popup.y + popup.height)
        assert.deepEqual(await geometry(), before)
        await page.setViewportSize({ width, height: 345 })
        await page.waitForFunction((height) => {
          const list = document.querySelector('.ui-chat-mention-menu')
          const bounds = list.getBoundingClientRect()
          const selected = list.querySelector('[aria-selected="true"]').getBoundingClientRect()
          return bounds.height < height && selected.top >= bounds.top && selected.bottom <= bounds.bottom
        }, popup.height)
        await input.press('Enter')
      }
      await menu.waitFor({ state: 'hidden' })
      await page.getByRole('button', { name: `Don’t send to Writer ${home ? 0 : 7}` }).waitFor()
      await page.waitForFunction(() => document.activeElement?.matches('.ui-chat-input'))
    },
    { viewport: { width, height: home ? 900 : 568 }, touch: !home },
  )
}

const called = (id, steps) => ({
  id,
  kind: 'pi.assistant',
  model: [
    {
      role: 'assistant',
      content: steps.map(([call, path]) => ({
        type: 'toolCall',
        id: call,
        name: 'read_doc',
        arguments: { space_id: 1, path },
      })),
      timestamp: START + 1000,
    },
  ],
})
const gave = (id, call, isError = false) => ({
  id,
  kind: 'pi.tool-result',
  model: [
    {
      role: 'toolResult',
      toolCallId: call,
      toolName: 'read_doc',
      isError,
      content: [{ type: 'text', text: isError ? 'no such file' : 'ok' }],
    },
  ],
})
const PATH = 'plans/2027/launch/partners-and-press/launch-plan-with-a-long-name.md'
const before = [asked(1, 'Read the plans'), answered(2, paragraphs(12)), asked(3, 'And the launch')]
const steps = [called(4, [['a', 'a.md']]), gave(5, 'a'), called(6, [['b', PATH]])]
const working = { entries: [...before, ...steps], turns: [turn(1, 2)], docs: { 'pi.live': { run: { taskId: 3 } } } }
const ended = {
  entries: [...before, ...steps, gave(7, 'b'), answered(8, 'All read.')],
  turns: [turn(1, 2), turn(3, 8)],
  docs: { 'pi.live': {} },
}

for (const [width, touch] of [
  [390, true],
  [1440, false],
]) {
  scenario(
    `an agent’s steps are one line that opens in place, with the keyboard too, at ${width}px`,
    async (s) => {
      const { page } = s
      const feed = await open(s, { width })
      await feed.emit(working)
      const group = page.locator('.ui-chat-steps-head .ui-disclosure-button')
      await group.waitFor()
      const top = () => group.evaluate((el) => Math.round(el.getBoundingClientRect().top))
      const height = () => group.evaluate((el) => Math.round(el.getBoundingClientRect().height))
      const tall = await height()
      if (touch) assert.ok(tall >= 44, `the line is ${tall}px high on a touch screen`)
      else assert.ok(tall <= 32, `the line is ${tall}px high with a mouse`)
      await feed.emit(ended)
      await page.getByText('All read.').waitFor()
      assert.equal(await height(), tall, 'the line changed its height when the turn ended')
      assert.equal(await page.locator('.ui-chat-tool').count(), 0)

      const still = await top()
      await group.focus()
      await page.keyboard.press('Enter')
      assert.equal(await group.getAttribute('aria-expanded'), 'true')
      const lines = page.locator('.ui-chat-tool .ui-disclosure-button')
      assert.equal(await lines.count(), 2)
      await page.waitForTimeout(200)
      assert.equal(await top(), still, 'opening the group moved it')
      await page.keyboard.press('Tab')
      await page.keyboard.press('Tab')
      assert.ok(await lines.nth(1).evaluate((el) => el === document.activeElement))
      const line = await lines.nth(1).evaluate((el) => Math.round(el.getBoundingClientRect().top))
      await page.keyboard.press('Space')
      const details = page.getByRole('region', { name: /^Details:/ })
      await details.waitFor()
      assert.ok((await details.textContent()).includes(PATH), 'the whole path is in the details')
      await page.waitForTimeout(200)
      assert.equal(
        await lines.nth(1).evaluate((el) => Math.round(el.getBoundingClientRect().top)),
        line,
        'opening a step moved it',
      )
      const wide = await page.locator('.ui-chat-transcript').evaluate((el) => el.scrollWidth - el.clientWidth)
      assert.equal(wide, 0, `the transcript scrolls sideways by ${wide}px`)
      await page.keyboard.press('Space')
      await details.waitFor({ state: 'detached' })
      assert.ok(await lines.nth(1).evaluate((el) => el === document.activeElement), 'the line lost the focus')
    },
    { touch },
  )
}

scenario('a failed step stays in view while its group is closed', async (s) => {
  const { page } = s
  const feed = await open(s, { width: 1440 })
  await feed.emit({ ...ended, entries: ended.entries.map((e) => (e.id === 7 ? gave(7, 'b', true) : e)) })
  await page.getByText('All read.').waitFor()
  const group = page.locator('.ui-chat-steps-head .ui-disclosure-button')
  assert.equal(await group.getAttribute('aria-expanded'), 'false')
  assert.match(await group.textContent(), /1 didn’t work/)
  const lines = page.locator('.ui-chat-tool')
  assert.equal(await lines.count(), 1)
  assert.equal(await lines.getAttribute('data-state'), 'failed')
  await lines.getByText('didn’t work').waitFor()
})
