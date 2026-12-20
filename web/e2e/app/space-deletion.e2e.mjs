import assert from 'node:assert/strict'
import { api, owner, scenario, setUp } from '../support.mjs'

scenario('space deletion: an admin asks for it, the space is archived, and cancelling restores it', async (s) => {
  const { page, context } = s
  await setUp(s)
  const made = await api(context, 'POST', '/api/workspaces/1/spaces', { name: 'Finance' })

  await page.goto('/w/1/admin/spaces')
  await page.getByRole('button', { name: 'Manage Finance' }).click()
  const space = page.getByRole('dialog', { name: 'Finance' })
  await space.getByRole('button', { name: 'Delete space…' }).click()

  const ask = page.getByRole('dialog', { name: 'Delete Finance?' })
  const confirm = ask.getByRole('button', { name: 'Delete space' })
  await ask.getByLabel(/Type the space’s name/).fill('finance')
  await ask.getByLabel('Your password').fill(owner.password)
  assert.equal(await confirm.isDisabled(), true)
  await ask.getByLabel(/Type the space’s name/).fill('Finance')
  await confirm.click()

  await space.getByText('Deletion requested', { exact: true }).waitFor()
  assert.equal(await ask.count(), 0)
  assert.equal(await space.getByRole('button', { name: 'Delete space…' }).count(), 0)
  assert.equal(await space.getByRole('button', { name: 'Unarchive' }).count(), 0)
  const requested = await api(context, 'GET', `/api/workspaces/1/spaces/${made.id}/deletion`)
  assert.equal(requested.state, 'requested')

  await page.reload()
  await page.getByRole('button', { name: 'Manage Finance' }).click()
  await space.getByText('Deletion requested', { exact: true }).waitFor()

  await space.getByRole('button', { name: 'Cancel deletion' }).click()
  const cancel = page.getByRole('dialog', { name: 'Cancel the deletion of Finance?' })
  await cancel.getByLabel('Your password').fill('not the password')
  await cancel.getByRole('button', { name: 'Cancel deletion' }).click()
  await cancel.getByRole('alert').waitFor()
  await cancel.getByLabel('Your password').fill(owner.password)
  await cancel.getByRole('button', { name: 'Cancel deletion' }).click()

  await space.getByRole('button', { name: 'Delete space…' }).waitFor()
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces?all=true')
  assert.equal(spaces.find((x) => x.id === made.id).archived_at, null)
})
