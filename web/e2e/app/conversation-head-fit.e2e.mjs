import assert from 'node:assert/strict'
import { api, scenario, setUp } from '../support.mjs'

const conversation = {
  id: 1,
  workspace_id: 1,
  title: 'Plan the launch week with the whole team and the agency',
  archived_at: null,
  created_at: '2026-12-01T10:00:00.000Z',
  updated_at: '2026-12-01T10:00:00.000Z',
  cli_permissions: 'ask',
  origin: null,
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
  running: false,
  pending_questions: 0,
  state_unknown: false,
  model: { provider: 'p', model_id: 'script-1' },
}

const SIZES = [
  { width: 820, height: 1100, touch: true },
  { width: 1024, height: 900, touch: false },
  { width: 390, height: 844, touch: true },
]

const clipped = (page, selector) =>
  page
    .locator(selector)
    .evaluateAll((nodes) =>
      nodes
        .filter((node) => node.scrollWidth > node.clientWidth)
        .map(
          (node) =>
            `${node.textContent} ${node.scrollWidth}>${node.clientWidth} pane ${node.closest('.ui-chat-list')?.clientWidth}`,
        ),
    )

for (const locale of ['en', 'pt-BR']) {
  for (const { width, height, touch } of SIZES.slice(0, 2)) {
    scenario(
      `the conversation list's title is read in full at ${width}px, ${locale}`,
      async (s) => {
        const { page, context } = s
        await setUp(s)
        await api(context, 'PATCH', '/api/me', { locale })
        await page.route('**/api/workspaces/1/conversations', (route) =>
          route.fulfill({ json: { conversations: [conversation] } }),
        )
        await page.goto('/w/1/conversations')
        const title = page.locator('.ui-chat-list .ui-pane-title')
        await title.waitFor()
        assert.deepEqual(await clipped(page, '.ui-chat-list .ui-pane-title'), [])
        const label = page.locator('.ui-chat-list .ui-pane-bar').getByRole('button', { name: /^(New|Nova)$/ })
        await label.waitFor()
        assert.ok(['New', 'Nova'].includes((await label.innerText()).trim()))
        const bar = await page.locator('.ui-chat-list .ui-pane-bar').boundingBox()
        for (const box of await page
          .locator('.ui-chat-list .ui-pane-actions > *')
          .evaluateAll((nodes) => nodes.map((node) => node.getBoundingClientRect().right))) {
          assert.ok(box <= bar.x + bar.width + 0.5)
        }
      },
      { viewport: { width, height }, touch },
    )
  }
}

const LABELS = {
  connecting: { en: 'Connecting…', 'pt-BR': 'Conectando…' },
  reconnecting: { en: 'Reconnecting…', 'pt-BR': 'Reconectando…' },
  gone: { en: 'No longer available', 'pt-BR': 'Não está mais disponível' },
}

const STATES = {
  connecting: async (page) => {
    await page.route('**/api/workspaces/1/conversations/1/events', () => {})
  },
  reconnecting: async (page) => {
    await page.route('**/api/workspaces/1/conversations/1/events', (route) => route.abort())
  },
  gone: async (page) => {
    let dropped = false
    await page.route(/\/api\/workspaces\/1\/conversations\/1$/, (route) =>
      dropped
        ? route.fulfill({ status: 404, json: { error: 'gone', code: 'conversation_not_found' } })
        : route.fulfill({ json: conversation }),
    )
    await page.route('**/api/workspaces/1/conversations/1/events', (route) => {
      dropped = true
      return route.fulfill({ status: 404, json: { error: 'gone', code: 'conversation_not_found' } })
    })
  },
}

for (const locale of ['en', 'pt-BR']) {
  for (const state of Object.keys(STATES)) {
    for (const { width, height, touch } of [SIZES[0], SIZES[2]]) {
      scenario(
        `the conversation head's ${state} status is never clipped at ${width}px, ${locale}`,
        async (s) => {
          const { page, context } = s
          await setUp(s)
          await api(context, 'PATCH', '/api/me', { locale })
          await page.route('**/api/workspaces/1/conversations', (route) =>
            route.fulfill({ json: { conversations: [conversation] } }),
          )
          await page.route('**/api/workspaces/1/conversations/1/members', (route) =>
            route.fulfill({ json: { members: [] } }),
          )
          await page.route('**/api/workspaces/1/conversations/1/model', (route) =>
            route.fulfill({ json: { provider: 'p', model_id: 'script-1' } }),
          )
          await STATES[state](page)
          if (state !== 'gone') {
            await page.route(/\/api\/workspaces\/1\/conversations\/1$/, (route) =>
              route.fulfill({ json: conversation }),
            )
          }
          await page.goto('/w/1/conversations/1')
          const slot = page.locator('.ui-chat-status-slot')
          await slot.locator('.ui-chat-status', { hasText: LABELS[state][locale] }).waitFor()
          assert.equal(await slot.getAttribute('aria-live'), 'polite')
          assert.deepEqual(await clipped(page, '.ui-chat-status'), [])
          const text = await slot.locator('.ui-chat-status').evaluate((node) => {
            const range = document.createRange()
            range.selectNodeContents(node)
            return range.getBoundingClientRect().width
          })
          const box = await slot.locator('.ui-chat-status').boundingBox()
          assert.ok(box.width >= text, `the badge is ${box.width}px for ${text}px of text`)
          const head = await page.locator('.ui-chat-head').boundingBox()
          assert.ok(box.x + box.width <= head.x + head.width + 0.5)
          for (const name of ['Share', 'More']) {
            const control = page.getByRole('button', { name: new RegExp(name) }).first()
            if (await control.count()) {
              const at = await control.boundingBox()
              assert.ok(at.x + at.width <= head.x + head.width + 0.5, `${name} leaves the head`)
            }
          }
        },
        { viewport: { width, height }, touch },
      )
    }
  }
}
