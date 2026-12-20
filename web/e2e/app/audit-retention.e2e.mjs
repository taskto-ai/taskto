import assert from 'node:assert/strict'
import { api, owner, scenario, setUp } from '../support.mjs'

scenario(
  'audit retention: an admin gives the workspace a shorter window after the preview, and clears it',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const url = '/api/workspaces/1/audit-retention'

    await page.goto('/w/1/admin/audit')
    const section = page.getByRole('region', { name: 'Retention' })
    await section.getByText('Follows the server').waitFor()
    await section.getByRole('button', { name: 'Change the window…' }).click()

    const change = page.getByRole('dialog', { name: 'Audit log retention' })
    await change.getByLabel(/^Days/).fill('29')
    assert.equal(await change.getByRole('button', { name: 'Preview what it removes' }).isDisabled(), true)
    await change.getByLabel(/^Days/).fill('400')
    assert.equal(await change.getByRole('button', { name: 'Preview what it removes' }).isDisabled(), true)
    await change.getByLabel(/^Days/).fill('30')
    await change.getByRole('button', { name: 'Preview what it removes' }).click()
    await change.getByRole('region', { name: 'What this change would remove' }).waitFor()
    assert.equal(await change.getByRole('button', { name: 'Shorten and save' }).isDisabled(), true)

    await change.getByLabel('Your password').fill('not the password')
    await change.getByRole('button', { name: 'Shorten and save' }).click()
    await change.getByRole('alert').waitFor()
    assert.equal((await api(context, 'GET', url)).keep_days, null)

    await change.getByLabel('Your password').fill(owner.password)
    await change.getByRole('button', { name: 'Shorten and save' }).click()
    await page.getByRole('region', { name: 'Notifications' }).getByText('Window saved').waitFor()
    await section.getByText(/^Set on .* by /).waitFor()
    const saved = await api(context, 'GET', url)
    assert.equal(saved.keep_days, 30)
    assert.equal(saved.effective_keep_days, 30)

    await section.getByRole('button', { name: 'Change the window…' }).click()
    await change.getByLabel('This workspace keeps audit events').selectOption('server')
    await change.getByLabel('Your password').fill(owner.password)
    await change.getByRole('button', { name: 'Save' }).click()
    await section.getByText(/^Cleared on .*The workspace follows the server\.$/).waitFor()
    assert.equal((await api(context, 'GET', url)).keep_days, null)
  },
)
