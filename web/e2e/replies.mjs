import { setUp } from './support.mjs'

const conversation = {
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

export async function openReply(s, text) {
  const { page } = s
  await setUp(s)
  const value = {
    entries: [
      { id: 1, kind: 'pi.user', model: [{ role: 'user', content: 'Plan it' }] },
      { id: 2, kind: 'pi.assistant', model: [{ role: 'assistant', content: [{ type: 'text', text }] }] },
    ],
    docs: { 'pi.live': {} },
  }
  await page.route(/\/api\/workspaces\/1\/conversations\/1$/, (route) => route.fulfill({ json: conversation }))
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/model$/, (route) =>
    route.fulfill({ json: { provider: 'script', model_id: 'a-model' } }),
  )
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/events$/, (route) =>
    route.fulfill({
      status: 200,
      headers: { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-store' },
      body: `data: ${JSON.stringify({ type: 'value', value })}\n\n`,
    }),
  )
  await page.goto('/w/1/conversations/1')
  await page.locator('.ui-chat-markdown').first().waitFor()
}

export async function streamReply(s) {
  const { page } = s
  await setUp(s)
  await page.addInitScript(() => {
    const Real = window.EventSource
    const live = []
    window.EventSource = function EventSource(url, init) {
      if (!String(url).endsWith('/conversations/1/events')) return new Real(url, init)
      const source = { readyState: 1, close() {} }
      live.push(source)
      setTimeout(() => source.onopen?.(new Event('open')), 0)
      return source
    }
    window.__emit = (value) => {
      for (const source of live) source.onmessage?.({ data: JSON.stringify({ type: 'value', value }) })
    }
  })
  await page.route(/\/api\/workspaces\/1\/conversations\/1$/, (route) => route.fulfill({ json: conversation }))
  await page.route(/\/api\/workspaces\/1\/conversations\/1\/model$/, (route) =>
    route.fulfill({ json: { provider: 'script', model_id: 'a-model' } }),
  )
  await page.goto('/w/1/conversations/1')
  await page.locator('.ui-chat-box').waitFor()
  const asked = { id: 1, kind: 'pi.user', model: [{ role: 'user', content: 'Plan it' }] }
  const message = (text) => ({ role: 'assistant', content: [{ type: 'text', text }] })
  const emit = (value) => page.evaluate((v) => window.__emit(v), value)
  return {
    write: (text) =>
      emit({
        entries: [asked],
        docs: { 'pi.live': { run: { taskId: 3 }, generation: { message: message(text) } } },
      }),
    save: (text) =>
      emit({ entries: [asked, { id: 2, kind: 'pi.assistant', model: [message(text)] }], docs: { 'pi.live': {} } }),
  }
}
