import assert from 'node:assert/strict'
import { api, owner, scenario, setUp } from '../support.mjs'

scenario(
  'workspace deletion: the operator requests it, the workspace shows as suspended, and cancelling restores it',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const made = await api(context, 'POST', '/api/workspaces', { name: 'Finance' })
    const finance = made.workspace.id

    await page.goto('/w/1/server/workspaces')
    const table = page.getByRole('table', { name: 'Workspaces on this server' })
    await table.getByRole('rowheader', { name: 'Finance' }).waitFor()
    assert.equal(await page.getByRole('button', { name: 'Delete Home' }).count(), 0)

    await page.getByRole('button', { name: 'Delete Finance' }).click()
    const asking = page.getByRole('dialog', { name: 'Delete Finance?' })
    const confirm = asking.getByRole('button', { name: 'Delete workspace' })
    await asking.getByLabel(/^Type the workspace’s name/).fill('Finance')
    assert.equal(await confirm.isDisabled(), true)
    await asking.getByLabel('Your password').fill('wrong password')
    await confirm.click()
    await asking.getByText('The current password is wrong.').waitFor()

    await asking.getByLabel('Your password').fill(owner.password)
    await confirm.click()
    const row = table.getByRole('row').filter({ hasText: 'Finance' })
    await row.getByText('Suspended: deletion requested').waitFor()
    await row.getByText(/Requested by Owner on/).waitFor()
    assert.equal(await page.getByRole('button', { name: 'Delete Finance' }).count(), 0)

    const refused = await context.request.fetch(`/api/workspaces/${finance}/spaces`)
    assert.equal(refused.status(), 403)
    assert.equal((await refused.json()).code, 'workspace_suspended')

    await page.goto(`/w/${finance}/conversations`)
    await page.getByRole('heading', { name: 'Finance is suspended' }).waitFor()
    await page.getByRole('button', { name: 'Workspace: Finance' }).click()
    await page
      .getByRole('menuitemradio', { name: /^Finance/ })
      .getByText('Suspended')
      .waitFor()
    await page.keyboard.press('Escape')

    await page.goto('/w/1/server/workspaces')
    await page.getByRole('button', { name: 'Cancel the deletion of Finance' }).click()
    const cancelling = page.getByRole('dialog', { name: 'Cancel the deletion of Finance?' })
    await cancelling.getByLabel('Your password').fill(owner.password)
    await cancelling.getByRole('button', { name: 'Cancel deletion' }).click()
    await page.getByRole('button', { name: 'Delete Finance' }).waitFor()
    await table.getByRole('row').filter({ hasText: 'Finance' }).getByText('Active').waitFor()

    await page.goto(`/w/${finance}/conversations`)
    await page.getByRole('heading', { name: 'Ask the agent' }).waitFor()
    assert.equal(await page.getByRole('heading', { name: 'Finance is suspended' }).count(), 0)
  },
)
