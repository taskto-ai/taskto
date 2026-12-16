import assert from 'node:assert/strict'
import { scenario, setUp } from '../support.mjs'

scenario(
  'an installed app share opens a private draft and waits for Send',
  async (s) => {
    const { page } = s
    await page.addInitScript(() => {
      const match = window.matchMedia.bind(window)
      window.matchMedia = (query) => match(query === '(display-mode: standalone)' ? 'all' : query)
    })
    await setUp(s)
    await page.waitForFunction(() => !!navigator.serviceWorker.controller)
    const last = '/api/workspaces/1/conversations/7'
    await page.route(`**${last}`, (r) =>
      r.fulfill({
        json: {
          id: 7,
          workspace_id: 1,
          role: 'owner',
          title: 'Shared notes',
          owner: { id: 1, name: 'Owner' },
          archived_at: null,
          cli_permissions: 'ask',
          created_at: '2026-12-14T10:00:00Z',
          updated_at: '2026-12-14T10:00:00Z',
        },
      }),
    )
    await page.route(`**${last}/members`, (r) =>
      r.fulfill({
        json: {
          members: [{ user: { id: 2, name: 'Reader' }, role: 'viewer' }],
        },
      }),
    )
    await page.route(`**${last}/events`, (r) => r.fulfill({ contentType: 'text/event-stream', body: '' }))
    await page.goto('/w/1/conversations/7')
    await page
      .getByRole('button', { name: /Files can’t be attached to a conversation that other people can read/ })
      .waitFor()
    const writes = []
    page.on('request', (r) => {
      if (r.method() !== 'GET' && /\/spaces\/\d+\/docs\/|\/conversations/.test(r.url())) writes.push(r)
    })
    const forwarded = []
    s.context.on('request', (r) => {
      if (r.serviceWorker() && r.method() === 'POST') forwarded.push(new URL(r.url()).pathname)
    })
    await page.evaluate(() => {
      const form = document.createElement('form')
      form.method = 'POST'
      form.action = '/share-target'
      form.enctype = 'multipart/form-data'
      const input = document.createElement('input')
      input.name = 'files'
      input.type = 'file'
      const transfer = new DataTransfer()
      transfer.items.add(new File(['%PDF-1.4'], 'plans.pdf', { type: 'application/pdf' }))
      input.files = transfer.files
      form.append(input)
      document.body.append(form)
      form.submit()
    })
    await page.waitForURL('**/share')
    await page.getByRole('button', { name: 'Remove plans.pdf' }).waitFor()
    assert.equal(await page.getByLabel('Message', { exact: true }).inputValue(), '')
    assert.equal(writes.length, 0)
    assert.deepEqual(forwarded, [])
    await page.route('**/api/workspaces/1/conversations', (r) => r.fulfill({ json: { id: 49 } }))
    await page.route('**/api/workspaces/1/conversations/49/messages', (r) => r.fulfill({ json: { submission_id: 1 } }))
    await page.getByRole('button', { name: 'Send', exact: true }).click()
    await page.waitForURL('**/w/1/conversations/49')
    assert.deepEqual(
      writes.map((r) => r.method()),
      ['PUT', 'POST', 'POST'],
    )
    assert.ok(writes.every((r) => !r.url().includes('plans.pdf')))
    assert.deepEqual(
      writes.slice(1).map((r) => new URL(r.url()).pathname),
      ['/api/workspaces/1/conversations', '/api/workspaces/1/conversations/49/messages'],
    )
    const { attachments, content } = writes.at(-1).postDataJSON()
    assert.equal(content, '')
    assert.match(attachments[0].path, /^attachments\/\d{4}-\d{2}-\d{2}\/shared-[\da-f-]+\.pdf$/)
    assert.ok(attachments[0].version)
    await page.goto('/share')
    await page.getByText(/Couldn’t open this share/).waitFor()
    await page.goto('/new')
    await page.getByRole('heading', { name: 'New conversation' }).waitFor()
    assert.equal(await page.getByLabel('Message', { exact: true }).inputValue(), '')
    await page.goto('/library')
    await page.waitForURL('**/w/1/knowledge')
  },
  { viewport: { width: 360, height: 780 }, touch: true },
)
