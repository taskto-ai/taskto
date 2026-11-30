import assert from 'node:assert/strict'
import { api, scenario, setUp } from '../support.mjs'

scenario('the command palette opens a document and lists an app', async (s) => {
  const { page, context } = s
  await setUp(s)
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const space = spaces.find((item) => item.kind === 'private')
  const base = `/api/workspaces/1/spaces/${space.id}`
  const put = await context.request.fetch(`${base}/docs/lantern-field.md`, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/octet-stream' },
    data: '# Lantern field notes\n\nA note kept for the command palette.',
  })
  assert.ok(put.ok(), `PUT document: ${put.status()} ${await put.text()}`)
  const { templates } = await api(context, 'GET', '/api/workspaces/1/app-templates')
  const template = templates.find((item) => !item.needs_board)
  const app = await api(context, 'POST', `${base}/app-templates/${template.id}/install`, {})
  await api(context, 'PATCH', `${base}/apps/${app.id}`, { version: app.version, name: 'Marble ledger' })

  await page.keyboard.press('Control+k')
  const box = page.getByRole('combobox', { name: 'Search' })
  await box.waitFor()
  await box.fill('lantern')
  await page.getByRole('option', { name: /Lantern field notes/ }).waitFor()
  await page.keyboard.press('Enter')
  await page.getByText('A note kept for the command palette.').waitFor()
  assert.match(new URL(page.url()).pathname, /\/w\/1\/knowledge\//)

  await page.keyboard.press('Control+k')
  await page.getByRole('combobox', { name: 'Search' }).fill('marble')
  await page.getByRole('option', { name: /Marble ledger/ }).waitFor()
})
