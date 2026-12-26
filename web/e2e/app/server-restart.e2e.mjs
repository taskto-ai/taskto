import assert from 'node:assert/strict'
import { api, owner, scenario, setUp } from '../support.mjs'

const settings = '/api/workspaces/1/server-settings'

scenario(
  'server restart: a feature is turned on in Server admin and is in use once the page says so',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    assert.ok(!(await api(context, 'GET', '/api/me')).computers)
    await page.goto('/w/1/server/agents')
    await page.getByRole('button', { name: 'Edit Paired computers' }).click()
    await page.getByRole('switch', { name: 'Paired computers' }).click()
    await page.getByLabel('Your password').fill(owner.password)
    await page.getByRole('button', { name: 'Save', exact: true }).click()

    const ask = page.getByRole('alertdialog', { name: 'Restart the server now?' })
    await ask.getByRole('button', { name: 'Later' }).click()
    await page.getByText('Restart the server to finish').waitFor()
    const before = await api(context, 'GET', settings)
    assert.deepEqual(before.restart.pending, ['paired_computers'])

    await page.getByRole('button', { name: 'Restart now' }).click()
    await ask.getByRole('button', { name: 'Restart now' }).click()
    await page.getByRole('dialog', { name: 'Restarting the server' }).waitFor()
    const done = page.getByRole('dialog', { name: 'The server is back' })
    await done.getByText('It is using the settings saved on these pages.').waitFor({ timeout: 60_000 })
    await done.getByRole('button', { name: 'Continue' }).click()

    await page.getByRole('button', { name: 'Edit Paired computers' }).waitFor()
    assert.equal(await page.getByText('Restart the server to finish').count(), 0)
    const after = await api(context, 'GET', settings)
    assert.notEqual(after.restart.instance, before.restart.instance)
    assert.deepEqual(after.restart.pending, [])
    assert.equal((await api(context, 'GET', '/api/me')).computers, true)
  },
  { publicUrl: true, serverArgs: ['-cli-workers', 'off'] },
)
