import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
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

const workerDir = mkdtempSync(join(tmpdir(), 'tt-worker-'))
const workerSocket = join(workerDir, 'worker.sock')

scenario(
  'server switches: the CLI workers unlock once their container answers, and are on after the restart',
  async (s) => {
    const { page, context } = s
    const worker = createServer((req, res) => {
      if (req.url !== '/occupancy') return res.writeHead(503).end()
      res.end(JSON.stringify({ running: 0, waiting: 0, max_turns: 8, max_per_user: 3, busiest_person: 0 }))
    })
    try {
      await setUp(s)
      const mode = async () =>
        (await api(context, 'GET', settings)).settings.find((item) => item.name === 'cli_workers')
      assert.equal((await mode()).value, 'off')
      await page.goto('/w/1/server/agents')
      const row = page.getByRole('listitem').filter({ hasText: 'docker compose --profile cli up -d' })
      await row.getByText('Not installed', { exact: true }).waitFor()
      assert.equal(await page.getByRole('button', { name: 'Edit CLI workers' }).count(), 0)

      await new Promise((resolve) => worker.listen(workerSocket, resolve))
      await row.getByRole('button', { name: 'Check again' }).click()
      await page.getByRole('button', { name: 'Edit CLI workers' }).click()
      await page.getByRole('combobox', { name: 'CLI workers' }).selectOption('container')
      await page.getByLabel('Your password').fill(owner.password)
      await page.getByRole('button', { name: 'Save', exact: true }).click()
      const ask = page.getByRole('alertdialog', { name: 'Restart the server now?' })
      await ask.getByRole('button', { name: 'Restart now' }).click()
      const done = page.getByRole('dialog', { name: 'The server is back' })
      await done.getByText('It is using the settings saved on these pages.').waitFor({ timeout: 60_000 })
      const after = await mode()
      assert.deepEqual([after.value, after.default, after.pending_restart], ['container', 'off', false])
    } finally {
      worker.closeAllConnections()
      await new Promise((resolve) => worker.close(resolve))
      rmSync(workerDir, { recursive: true, force: true })
    }
  },
  { publicUrl: true, serverArgs: ['-cli-worker-socket', workerSocket] },
)
