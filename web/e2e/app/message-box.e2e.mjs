import assert from 'node:assert/strict'
import { scenario, setUp } from '../support.mjs'

const meta = {
  id: 1,
  workspace_id: 1,
  title: 'Plans',
  archived_at: null,
  created_at: '2026-12-06T10:00:00.000Z',
  updated_at: '2026-12-06T10:00:00.000Z',
  cli_permissions: 'allow_all',
  effort: 'high',
  origin: null,
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
}

async function open({ page, server }, { width, colorScheme = 'light' }) {
  await setUp({ page, server })
  const base = /\/api\/workspaces\/1\/conversations\/1/.source
  const json = (path, body) => page.route(new RegExp(`${base}${path}$`), (route) => route.fulfill({ json: body }))
  await json('', meta)
  await json('/members', { members: [] })
  await json('/model', { provider: 'cli-claude', model_id: 'opus' })
  await json('/cli-permissions', { requests: [] })
  await page.route(/\/api\/workspaces\/1\/models$/, (route) =>
    route.fulfill({
      json: {
        providers: [
          {
            provider: 'cli-claude',
            name: 'Claude Code',
            scope: 'cli',
            models: [{ id: 'opus', name: 'Opus', effort: true }],
          },
        ],
      },
    }),
  )
  await page.route(new RegExp(`${base}/events$`), (route) =>
    route.fulfill({
      status: 200,
      headers: { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-store' },
      body: `data: ${JSON.stringify({ type: 'value', value: { entries: [], docs: { 'pi.live': {} } } })}\n\n`,
    }),
  )
  await page.emulateMedia({ colorScheme })
  await page.setViewportSize({ width, height: 900 })
  await page.goto('/w/1/conversations/1')
  const permission = page.getByRole('button', { name: 'Permissions: Acts without asking' })
  await permission.waitFor()
  return permission
}

for (const colorScheme of ['light', 'dark']) {
  scenario(`the message box has one row of controls that starts where its text starts, ${colorScheme}`, async (s) => {
    const { page } = s
    const permission = await open(s, { width: 1600, colorScheme })
    const m = await page.evaluate(() => {
      const shown = (selector) =>
        [...document.querySelectorAll(selector)].map((el) => el.getBoundingClientRect()).filter((r) => r.width > 0)
      const middle = (r) => r.top + r.height / 2
      const input = document.querySelector('.ui-chat-input')
      const controls = shown('.ui-chat-toolbar button')
      const labels = shown('.ui-chat-toolbar-chip .ui-menu-button-value').map(middle)
      return {
        middles: Math.max(...controls.map(middle)) - Math.min(...controls.map(middle)),
        labels: Math.max(...labels) - Math.min(...labels),
        heights: new Set(shown('.ui-chat-toolbar-chip').map((r) => r.height)).size,
        text: input.getBoundingClientRect().left + Number.parseFloat(getComputedStyle(input).paddingInlineStart),
        mark: shown('.ui-chat-toolbar-chip .ui-menu-button-text')[0].left,
      }
    })
    assert.ok(m.middles <= 1, `the controls' middles differ by ${m.middles}px`)
    assert.ok(m.labels <= 1, `the labels' middles differ by ${m.labels}px`)
    assert.equal(m.heights, 1, 'every choice has the same height')
    assert.ok(Math.abs(m.text - m.mark) <= 1.5, `the text starts at ${m.text}px and the first mark at ${m.mark}px`)
    const look = (locator) => locator.evaluate((el) => getComputedStyle(el).color)
    assert.notEqual(
      await look(permission),
      await look(page.getByRole('button', { name: /^Model:/ })),
      'acting without asking has a colour of its own',
    )
  })
}

scenario(
  'on a narrow phone, acting without asking is readable in full and its menu explains it',
  async (s) => {
    const { page } = s
    const permission = await open(s, { width: 320 })
    const label = permission.locator('.ui-menu-button-value')
    assert.equal(await label.textContent(), 'Acts without asking')
    assert.ok(await label.evaluate((el) => el.scrollWidth <= el.clientWidth + 1), 'the label is cut')
    await permission.tap()
    await page.getByRole('menu').getByText('It runs commands, edits files').waitFor()
    await page.getByRole('menu').getByText('You approve each command').waitFor()
  },
  { touch: true },
)

scenario(
  'on a narrow phone with the keyboard open, Send stays above it in a chat, a new chat and Home',
  async (s) => {
    const { page } = s
    await open(s, { width: 320 })
    await page.setViewportSize({ width: 320, height: 568 })
    for (const path of ['/w/1/conversations/1', '/w/1/conversations', '/w/1/home']) {
      await page.goto(path)
      const input = page.locator('.ui-chat-input')
      await input.fill('Keep the receipt attached to the expense.')
      await page.evaluate(() => {
        Object.defineProperty(window.visualViewport, 'height', { value: 250, configurable: true })
        window.visualViewport.dispatchEvent(new Event('resize'))
      })
      await page.locator('html[data-keyboard="open"]').waitFor()
      await input.press('End')
      await page.keyboard.type('!')
      await page.waitForTimeout(300)
      const rect = (locator) => locator.evaluate((el) => el.getBoundingClientRect().toJSON())
      const send = await rect(page.locator('.ui-chat-send'))
      const field = await rect(input)
      assert.ok(field.top >= 0, `${path}: the text starts at ${field.top}px`)
      assert.ok(send.top >= field.bottom - 1 && send.bottom <= 250, `${path}: Send is at ${send.top}–${send.bottom}px`)
    }
  },
  { touch: true },
)
