import assert from 'node:assert/strict'
import { api, scenario, setUp } from '../support.mjs'

scenario('Home intercepts a key before native insertion and saves it outside the conversation', async (s) => {
  const { page, context, server } = s
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await setUp(s)
  await page.goto('/w/1/home')
  const input = page.getByRole('combobox', { name: 'Message' })
  const path = '/api/me/workspaces/1/keys'
  const probe = ['sk', 'test', 'example'.repeat(4)].join('-')
  const destinations = []
  page.on('request', (request) => {
    if (request.postData()?.includes(probe) || request.url().includes(probe)) {
      destinations.push(new URL(request.url()).pathname)
    }
  })
  await input.fill('original')
  await input.evaluate((el) => {
    el.addEventListener('input', () => el.setAttribute('data-edited', 'true'))
  })
  await page.evaluate((text) => navigator.clipboard.writeText(text), probe)
  await input.press('ControlOrMeta+v')
  const dialog = page.getByRole('dialog', { name: 'This paste looks like a key' })
  await dialog.waitFor()
  assert.equal(await input.inputValue(), 'original')
  await dialog.getByLabel('Key name').fill('EXAMPLE')
  await dialog.getByRole('button', { name: 'Save privately' }).click()
  await dialog.waitFor({ state: 'hidden' })
  assert.equal(await input.getAttribute('data-edited'), null)
  assert.equal(await input.inputValue(), 'original')
  assert.equal(await page.evaluate((text) => JSON.stringify(localStorage).includes(text), probe), false)
  assert.deepEqual(destinations, [path])
  assert.equal(server.logs().includes(probe), false)
  const { keys } = await api(context, 'GET', path)
  assert.deepEqual(keys, [{ id: keys[0].id, name: 'EXAMPLE' }])
  await page.goto('/w/1/settings/keys')
  await page.getByRole('button', { name: 'Remove EXAMPLE' }).click()
  await page.getByRole('alertdialog').getByRole('button', { name: 'Remove' }).click()
  await page.getByText(/No keys saved/).waitFor()
  assert.deepEqual((await api(context, 'GET', path)).keys, [])
})
