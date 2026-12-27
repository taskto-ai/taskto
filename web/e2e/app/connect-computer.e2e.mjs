import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'
import { api, owner, scenario, setUp } from '../support.mjs'

const bin = process.env.TASKTO_WEB_E2E_BIN || fileURLToPath(new URL('../../../bin/taskto', import.meta.url))

const whose = (server, code) =>
  JSON.parse(
    execFileSync(bin, ['node', 'pair-account', '--server', server, '--json'], {
      input: `${code}\n`,
      encoding: 'utf8',
      timeout: 30_000,
    }),
  )

scenario(
  'connect this computer: in the desktop app the password leads to a link whose code the node reads without using it',
  async (s) => {
    const { page, context, messages } = s
    await setUp(s)
    await page.goto('/w/1/settings/computers')
    await page.getByRole('button', { name: 'Connect this computer' }).first().click()
    const dialog = page.getByRole('dialog', { name: 'Connect this computer' })
    await dialog.getByLabel('Your password').fill(owner.password)
    await dialog.getByRole('button', { name: 'Continue' }).click()
    const link = dialog.getByRole('link', { name: 'Ask the app to connect' })
    const offer = new URL(await link.getAttribute('href'))
    assert.equal(offer.protocol, 'taskto:')
    assert.deepEqual([...offer.searchParams.keys()], ['server', 'code'])
    const server = offer.searchParams.get('server')
    const code = offer.searchParams.get('code')
    assert.equal(server, new URL(page.url()).origin)
    for (let i = 0; i < 2; i++) assert.deepEqual(whose(server, code), { state: 'valid', account: owner.email })
    const paired = await context.request.post('/node/pair', { data: { code, name: 'laptop' } })
    assert.equal(paired.status(), 201)
    assert.deepEqual(whose(server, code), { state: 'refused', account: '' })
    await dialog.getByRole('button', { name: 'Done' }).click()
    await page.getByText('Waiting for you').waitFor()
    assert.equal((await api(context, 'GET', '/api/me/nodes')).nodes.length, 1)
    assert.deepEqual(messages, [])
  },
  { serverArgs: ['-paired-computers'], contextOptions: { userAgent: 'Mozilla/5.0 Chrome/140.0 taskto-desktop/1.0.0' } },
)
