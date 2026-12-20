import assert from 'node:assert/strict'
import { api, owner, scenario, setUp } from '../support.mjs'

scenario('space retention: an admin gives a space a shorter window after the preview, and clears it', async (s) => {
  const { page, context } = s
  await setUp(s)
  const made = await api(context, 'POST', '/api/workspaces/1/spaces', { name: 'Finance' })
  const url = `/api/workspaces/1/spaces/${made.id}/retention`

  await page.goto('/w/1/admin/spaces')
  await page.getByRole('button', { name: 'Manage Finance' }).click()
  const space = page.getByRole('dialog', { name: 'Finance' })
  await space.getByText('Follows the server').waitFor()
  await space.getByRole('button', { name: 'Change the window…' }).click()

  const change = page.getByRole('dialog', { name: 'Deleted records of Finance' })
  await change.getByLabel(/^Days/).fill('90')
  assert.equal(await change.getByRole('button', { name: 'Preview what it removes' }).isDisabled(), true)
  await change.getByLabel(/^Days/).fill('30')
  await change.getByRole('button', { name: 'Preview what it removes' }).click()
  await change.getByText(/Nothing would be removed/).waitFor()
  assert.equal(await change.getByRole('button', { name: 'Shorten and save' }).isDisabled(), true)

  await change.getByLabel('Your password').fill('not the password')
  await change.getByRole('button', { name: 'Shorten and save' }).click()
  await change.getByRole('alert').waitFor()
  assert.equal((await api(context, 'GET', url)).keep_days, null)

  await change.getByLabel('Your password').fill(owner.password)
  await change.getByRole('button', { name: 'Shorten and save' }).click()
  await page.getByRole('region', { name: 'Notifications' }).getByText('Window saved').waitFor()
  await space.getByText(/^Set on .* by /).waitFor()
  const saved = await api(context, 'GET', url)
  assert.equal(saved.keep_days, 30)
  assert.equal(saved.effective_keep_days, 30)

  await space.getByRole('button', { name: 'Change the window…' }).click()
  await change.getByLabel('This space keeps deleted records').selectOption('server')
  await change.getByLabel('Your password').fill(owner.password)
  await change.getByRole('button', { name: 'Save' }).click()
  await space.getByText(/^Cleared on .*The space follows the server\.$/).waitFor()
  assert.equal((await api(context, 'GET', url)).keep_days, null)
})
