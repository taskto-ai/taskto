import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { api, scenario, setUp, splitFromMenu } from '../support.mjs'

const template = JSON.parse(
  readFileSync(new URL('../../../internal/apps/templates/expense-tracker.json', import.meta.url), 'utf8'),
)

const conversation = {
  id: 7,
  workspace_id: 1,
  title: 'Expense tracker',
  archived_at: null,
  created_at: '2026-12-10T12:00:00Z',
  updated_at: '2026-12-10T12:00:00Z',
  cli_permissions: 'ask',
  role: 'owner',
  owner: { id: 1, name: 'Owner', agent: false },
}

async function openBuilder(s) {
  const { page, context } = s
  await setUp(s)
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const space = spaces.find((x) => x.kind === 'private')
  const app = await api(context, 'POST', `/api/workspaces/1/spaces/${space.id}/apps`, {
    name: template.name,
    definition: template.definition,
  })
  const entries = [
    {
      id: 1,
      kind: 'pi.assistant',
      model: [
        {
          role: 'assistant',
          content: [{ type: 'toolCall', id: 'draft', name: 'create_app', arguments: { space_id: space.id } }],
        },
      ],
    },
    {
      id: 2,
      kind: 'pi.tool',
      model: [
        {
          role: 'toolResult',
          toolCallId: 'draft',
          toolName: 'create_app',
          content: [{ type: 'text', text: JSON.stringify(app) }],
        },
      ],
    },
  ]
  await page.route(`**/api/workspaces/1/conversations/${conversation.id}`, (route) =>
    route.fulfill({ json: conversation }),
  )
  await page.route(`**/api/workspaces/1/conversations/${conversation.id}/entries`, (route) =>
    route.fulfill({ json: { entries: [] } }),
  )
  await page.route(`**/api/workspaces/1/conversations/${conversation.id}/events`, (route) =>
    route.fulfill({
      contentType: 'text/event-stream',
      body: `retry: 600000\ndata: ${JSON.stringify({ type: 'value', value: { entries, docs: { 'pi.live': {} } } })}\n\n`,
    }),
  )
  await page.evaluate(
    ([id, spaceId, createdAt]) => {
      localStorage.setItem('taskto:drafts-of', '1')
      localStorage.setItem(
        `taskto:builder:1:1:${id}`,
        JSON.stringify({ space: spaceId, since: 0, conversationCreatedAt: createdAt }),
      )
    },
    [conversation.id, space.id, conversation.created_at],
  )
  await page.goto(`/w/1/apps/build-${conversation.id}`)
}

async function fitPane(page, target) {
  const bar = page.getByRole('separator')
  const builder = page.locator('.apps-builder').first()
  for (let attempt = 0; attempt < 6; attempt++) {
    const width = (await builder.boundingBox()).width
    if (Math.abs(width - target) <= 6) return
    const at = await bar.boundingBox()
    const first = await page.evaluate(() =>
      document.querySelectorAll('.desk-pane')[0].contains(document.querySelector('.apps-builder')),
    )
    const delta = (target - width) * (first ? 1 : -1)
    const y = at.y + at.height / 2
    await page.mouse.move(at.x + at.width / 2, y)
    await page.mouse.down()
    await page.mouse.move(at.x + at.width / 2 + delta, y, { steps: 6 })
    await page.mouse.up()
  }
}

scenario(
  'the reconnecting notice never pushes Send out of a narrow builder pane',
  async (s) => {
    const { page } = s
    await openBuilder(s)
    await page.setViewportSize({ width: 1640, height: 900 })
    await splitFromMenu(page)
    await page.waitForFunction(() => document.querySelectorAll('.desk-pane').length === 2)
    const build = page.getByRole('region', { name: 'Build', exact: true })
    await page.getByRole('radiogroup', { name: 'Builder view' }).getByRole('radio', { name: 'Build' }).check()
    const notice = build.getByText('Reconnecting…')
    for (const width of [250, 200, 300, 400]) {
      await fitPane(page, width)
      await notice.waitFor({ timeout: 15_000 })
      const send = build.getByRole('button', { name: 'Send', exact: true })
      await send.waitFor()
      const pane = await page.locator('.apps-builder').first().boundingBox()
      const box = await send.boundingBox()
      assert.ok(
        box.x >= pane.x - 1 && box.x + box.width <= pane.x + pane.width + 1,
        `${Math.round(pane.width)}px: Send ${JSON.stringify(box)} outside pane ${JSON.stringify(pane)}`,
      )
      const sizes = await build.evaluate((el) => ({ visible: el.clientWidth, needed: el.scrollWidth }))
      assert.ok(sizes.needed <= sizes.visible + 1, `${Math.round(pane.width)}px: ${JSON.stringify(sizes)}`)
    }
  },
  { touch: true },
)

scenario(
  'the reconnecting notice keeps Send in view above a short keyboard-sized viewport',
  async (s) => {
    const { page } = s
    await openBuilder(s)
    await page.setViewportSize({ width: 390, height: 844 })
    const build = page.getByRole('region', { name: 'Build', exact: true })
    const notice = build.getByText('Reconnecting…')
    await notice.waitFor({ timeout: 15_000 })
    await build.getByPlaceholder('Message the agent').fill('Keep the receipt attached to the expense.')
    await page.evaluate(() => {
      const viewport = window.visualViewport
      Object.defineProperty(viewport, 'height', { value: 250, configurable: true })
      viewport.dispatchEvent(new Event('resize'))
    })
    const send = await build.getByRole('button', { name: 'Send', exact: true }).boundingBox()
    assert.ok(send.y >= 0 && send.y + send.height <= 250, JSON.stringify(send))
    const line = await notice.boundingBox()
    assert.ok(line.y >= 0 && line.y + line.height <= send.y, JSON.stringify(line))
  },
  { touch: true },
)
