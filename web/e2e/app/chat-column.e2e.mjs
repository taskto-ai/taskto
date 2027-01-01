import assert from 'node:assert/strict'
import { scenario, setUp } from '../support.mjs'

const LONG_TITLE = `${'A very long conversation title '.repeat(8)}${'x'.repeat(60)}`
const MODEL = 'a-model-with-a-rather-long-name-for-the-chip'

const meta = (title = 'Plans', role = 'owner') => ({
  id: 1,
  workspace_id: 1,
  title,
  archived_at: null,
  created_at: '2026-11-18T10:00:00.000Z',
  updated_at: '2026-11-18T10:00:00.000Z',
  cli_permissions: 'ask',
  origin: { kind: 'routine', routine_id: 3 },
  role,
  owner: { id: 1, name: 'Ana' },
})

const entry = (id, role, text) => ({
  id,
  kind: role === 'user' ? 'pi.user' : 'pi.assistant',
  model: [{ role, content: role === 'user' ? text : [{ type: 'text', text }] }],
})

const PROSE = 'A long line of words that goes on and on without any break. '.repeat(40)
const CODE = `\`\`\`\n${'const longLine = "a line of code that is wider than the reading measure of the prose" + more\n'.repeat(3)}\`\`\``
const WIDE = Array.from({ length: 12 }, (_, i) => `a_long_column_name_${i}`)
const TABLE = [WIDE, WIDE.map(() => '---'), WIDE].map((cells) => `| ${cells.join(' | ')} |`).join('\n')

async function mockConversation(page, { title = 'Plans', role = 'owner', gone = false } = {}) {
  const NOT_FOUND = { status: 404, json: { error: 'gone', code: 'conversation_not_found' } }
  let dropped = false
  const opened = Promise.withResolvers()
  await page.route(/\/api\/workspaces\/1\/conversations\/1$/, async (route) => {
    if (dropped) return route.fulfill(NOT_FOUND)
    await route.fulfill({ json: meta(title, role) })
    opened.resolve()
  })
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/model$/, (route) =>
    route.fulfill({ json: { provider: 'script', model_id: MODEL } }),
  )
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/events$/, async (route) => {
    if (gone) {
      await opened.promise
      dropped = true
      return route.fulfill(NOT_FOUND)
    }
    const value = {
      type: 'value',
      value: {
        entries: [entry(1, 'user', 'Show me'), entry(2, 'assistant', `${PROSE}\n\n${CODE}\n\n${TABLE}`)],
        docs: { 'pi.live': {} },
      },
    }
    return route.fulfill({
      status: 200,
      headers: { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-store' },
      body: `data: ${JSON.stringify(value)}\n\n`,
    })
  })
}

async function open(s, { width, height = 1000, root = 16, ...mock }) {
  const { page } = s
  await setUp(s)
  await page.setViewportSize({ width, height })
  await mockConversation(page, mock)
  await page.goto('/w/1/conversations/1')
  await page.locator('.ui-chat-head').waitFor()
  await page.evaluate((px) => document.documentElement.style.setProperty('font-size', `${px}px`), root)
  await page.waitForTimeout(150)
}

const widths = (page) =>
  page.evaluate(() => {
    const w = (selector) => document.querySelector(selector)?.getBoundingClientRect().width
    const transcript = document.querySelector('.ui-chat-transcript')
    const style = getComputedStyle(transcript)
    const inner = transcript.clientWidth - parseFloat(style.paddingInlineStart) - parseFloat(style.paddingInlineEnd)
    const cell = document.querySelector('.ui-chat-markdown .ui-prose')
    const widest = (selector) =>
      Math.max(...[...cell.querySelectorAll(selector)].map((el) => el.getBoundingClientRect().width))
    return {
      inner,
      column: w('.ui-chat-column'),
      composer: w('.ui-chat-composer-column'),
      columnStart: document.querySelector('.ui-chat-column').getBoundingClientRect().left,
      composerStart: document.querySelector('.ui-chat-composer-column').getBoundingClientRect().left,
      proseStart: cell.querySelector('p').getBoundingClientRect().left,
      codeStart: cell.querySelector('.ui-code').getBoundingClientRect().left,
      tableStart: cell.querySelector('.ui-prose-table').getBoundingClientRect().left,
      composerEnd: document.querySelector('.ui-chat-composer-column')?.getBoundingClientRect().right,
      questionEnd: document.querySelector('.ui-chat-msg[data-role="user"]')?.getBoundingClientRect().right,
      prose: widest(':scope > p'),
      pre: widest(':scope > .ui-code'),
      table: widest(':scope > .ui-prose-table'),
    }
  })

for (const width of [1500, 1920, 3440]) {
  scenario(
    `chat centers the composer, question and readable text with room for wide output at ${width}px`,
    async (s) => {
      const { page } = s
      await open(s, { width })
      await page.locator('.ui-chat-markdown pre').waitFor()
      const m = await widths(page)
      assert.ok(Math.abs(m.column - m.inner) < 1.5, `column ${m.column}px, wanted ${m.inner}px`)
      assert.ok(Math.abs(m.composer - Math.min(1040, m.inner)) < 1.5)
      assert.ok(Math.abs(m.composerStart - m.columnStart - (m.inner - m.composer) / 2) < 1.5)
      assert.ok(Math.abs(m.proseStart - m.composerStart) < 1.5)
      assert.ok(
        Math.abs(m.questionEnd - m.composerEnd) < 1.5,
        `question ends at ${m.questionEnd}px, chat box at ${m.composerEnd}px`,
      )
      if (width === 1920) assert.ok(m.column > 1000, `column ${m.column}px at ${width}px`)
      assert.ok(m.prose <= 760.5, `prose ${m.prose}px is wider than the reading measure`)
      assert.ok(Math.abs(m.codeStart - m.proseStart) < 1.5 && Math.abs(m.tableStart - m.proseStart) < 1.5)
      assert.ok(Math.abs(m.pre - m.composer) < 1.5, `code ${m.pre}px is not as wide as the chat box`)
      assert.ok(m.table > 760.5, `table ${m.table}px does not use the column`)
    },
  )

  scenario(`a notice is as wide as the pane at ${width}px`, async (s) => {
    const { page } = s
    await open(s, { width, role: 'viewer' })
    await page.locator('.ui-chat-notices > *').first().waitFor()
    const m = await page.evaluate(() => {
      const notices = document.querySelector('.ui-chat-notices')
      const style = getComputedStyle(notices)
      return {
        inner: notices.clientWidth - parseFloat(style.paddingInlineStart) - parseFloat(style.paddingInlineEnd),
        notice: document.querySelector('.ui-chat-notices > *').getBoundingClientRect().width,
      }
    })
    assert.ok(m.inner > 800, `the notices area is ${m.inner}px`)
    assert.ok(Math.abs(m.notice - m.inner) < 1.5, `notice ${m.notice}px, wanted ${m.inner}px`)
  })
}

for (const title of ['Plans', LONG_TITLE]) {
  scenario(
    `the title button's focus ring is not clipped for ${title.length > 10 ? 'a long' : 'a short'} title`,
    async (s) => {
      const { page } = s
      await open(s, { width: 1280, title })
      const button = page.locator('.ui-chat-title-button')
      await button.waitFor()
      await button.focus()
      await page.keyboard.press('Shift+Tab')
      await page.keyboard.press('Tab')
      assert.equal(
        await page.evaluate(() => document.activeElement?.className),
        await button.evaluate((el) => el.className),
        'the title button takes focus after the back link',
      )
      const m = await page.evaluate(() => {
        const button = document.activeElement
        const box = button.closest('.ui-chat-title').getBoundingClientRect()
        const r = button.getBoundingClientRect()
        const style = getComputedStyle(button)
        const ring = parseFloat(style.outlineWidth) + parseFloat(style.outlineOffset)
        const heading = getComputedStyle(button.closest('.ui-chat-title'))
        return {
          isTitle: button.classList.contains('ui-chat-title-button'),
          ring,
          left: r.left - ring - box.left,
          right: box.right - (r.right + ring),
          top: r.top - ring - box.top,
          bottom: box.bottom - (r.bottom + ring),
          clips: heading.overflowX !== 'visible',
        }
      })
      assert.ok(m.isTitle, 'the title button takes focus after the back link')
      assert.ok(m.ring >= 4, `the focus ring is ${m.ring}px`)
      assert.ok(m.clips, 'the title still clips a long title')
      for (const side of ['left', 'right', 'top', 'bottom'])
        assert.ok(m[side] >= -0.5, `the focus ring is cut ${-m[side]}px on the ${side} by the title`)
    },
  )
}

for (const width of [320, 390, 1000, 1280]) {
  for (const root of [16, 20]) {
    scenario(
      `the header keeps its controls inside and the status whole at ${width}px with a ${root}px root font`,
      async (s) => {
        const { page } = s
        await open(s, { width, root, title: LONG_TITLE, gone: true })
        await page.locator('.ui-chat-status', { hasText: 'No longer available' }).waitFor()
        const m = await page.evaluate(() => {
          const rect = (el) => el.getBoundingClientRect()
          const head = document.querySelector('.ui-chat-head')
          const box = rect(head)
          const title = document.querySelector('.ui-chat-title-button')
          const label = title.querySelector('.ui-button-label')
          const fixed = [...head.querySelectorAll('.ui-chat-actions button, .ui-menu button, .ui-chat-status')]
          const chips = document.querySelector('.ui-chat-chips')
          return {
            height: box.height,
            title: rect(title).width,
            titleEllipsis: label.scrollWidth > label.clientWidth,
            statusClipped: [...head.querySelectorAll('.ui-chat-status')].some((el) => el.scrollWidth > el.clientWidth),
            overflow: document.documentElement.scrollWidth - document.documentElement.clientWidth,
            headOverflow: head.scrollWidth - head.clientWidth,
            outside: fixed
              .filter((el) => {
                const r = rect(el)
                return r.left < box.left - 0.5 || r.right > box.right + 0.5
              })
              .map((el) => el.className || el.getAttribute('aria-label')),
            tops: [...new Set([...head.children].map((c) => Math.round(rect(c).top / 8)))].length,
            fixedCount: fixed.length,
            chips: chips ? getComputedStyle(chips).display !== 'none' : false,
            wide:
              parseFloat(getComputedStyle(head).width) >
              40 * parseFloat(getComputedStyle(document.documentElement).fontSize),
          }
        })
        assert.ok(m.fixedCount >= 4, `${m.fixedCount} fixed controls`)
        assert.ok(m.height < (m.wide ? 56 : 84) * (root / 16), `the header is ${m.height}px tall`)
        assert.equal(m.statusClipped, false, 'the status is cut')
        assert.ok(m.title > 0, 'the title keeps some width')
        assert.ok(m.titleEllipsis, 'a long title is cut with an ellipsis')
        assert.equal(m.overflow, 0, 'the page scrolls sideways')
        assert.equal(m.headOverflow, 0, 'the header overflows')
        assert.deepEqual(m.outside, [], 'controls outside the header')
        assert.equal(
          m.chips,
          m.wide,
          `chips ${m.chips ? 'shown' : 'hidden'} at ${width}px with the header ${m.wide ? 'wider' : 'narrower'} than 40rem`,
        )
      },
    )
  }
}
