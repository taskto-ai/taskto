import assert from 'node:assert/strict'
import {
  addExpense,
  api,
  installExpenseTracker,
  openAbout,
  uninterceptedScenario as scenario,
  setUp,
} from '../support.mjs'

scenario('a record added offline is kept on the device and syncs when back online', async (s) => {
  const { page, context } = s
  await setUp(s)
  const app = await installExpenseTracker(s)

  await openAbout(page)
  await page.getByRole('button', { name: 'Download Expense tracker for offline use' }).click()
  await page.getByText(/^Ready offline, /).waitFor()

  await page.waitForFunction(() => navigator.serviceWorker.ready.then(() => true), null, { timeout: 15_000 })
  await context.setOffline(true)
  await page.reload()
  await page.getByRole('heading', { name: 'Offline', exact: true }).waitFor()
  await page.getByRole('button', { name: 'Open Expense tracker' }).click()

  await addExpense(page, { what: 'Train ticket', amount: 18 })
  await page.getByText('Saved on this device').first().waitFor()
  await page.getByText('Train ticket').first().waitFor()

  await page.reload()
  await page.getByRole('heading', { name: 'Offline', exact: true }).waitFor()
  await page.getByRole('button', { name: 'Open Expense tracker' }).click()
  await page.getByText('Train ticket').first().waitFor()
  await page.getByText('Saved on this device, waiting to sync').first().waitFor()

  await context.setOffline(false)
  await openAbout(page)
  await page.getByText('Synced', { exact: true }).first().waitFor()
  const { records } = await api(context, 'GET', app.records)
  assert.equal(records.length, 1)
  assert.equal(records[0].data.description, 'Train ticket')
  assert.equal(Number(records[0].data.amount), 18)
  assert.equal(records[0].created_by.name, 'Owner')
})

scenario('a downloaded app’s own address opens that app when the page is loaded with no connection', async (s) => {
  const { page, context } = s
  await setUp(s)
  const { records } = await installExpenseTracker(s)
  const [, spaceId, appId] = /spaces\/(\d+)\/apps\/(\d+)\//.exec(records)
  const run = `/w/1/run/${spaceId}-${appId}`

  await openAbout(page)
  await page.getByRole('button', { name: 'Download Expense tracker for offline use' }).click()
  await page.getByText(/^Ready offline, /).waitFor()
  await page.waitForFunction(() => navigator.serviceWorker.ready.then(() => true), null, { timeout: 15_000 })

  await context.setOffline(true)
  await page.goto(run)
  await page.getByRole('heading', { level: 1, name: 'Expense tracker' }).waitFor()
  await page.getByRole('button', { name: 'New expense' }).waitFor()
  assert.equal(new URL(page.url()).pathname, run)
  assert.equal(await page.title(), 'Expense tracker – taskto.ai')
  assert.equal(await page.getByRole('button', { name: 'Open Expense tracker' }).count(), 0)
  assert.equal(
    await page.getByRole('link', { name: 'Open in taskto.ai' }).getAttribute('href'),
    `/w/1/apps/${spaceId}-${appId}`,
  )

  await page.getByRole('button', { name: 'Back to the downloaded apps' }).click()
  await page.getByRole('button', { name: 'Open Expense tracker' }).waitFor()

  await page.goto(run)
  await page.getByRole('heading', { level: 1, name: 'Expense tracker' }).waitFor()
  await page.getByRole('link', { name: 'Open in taskto.ai' }).click()
  await page.getByRole('button', { name: 'Open Expense tracker' }).waitFor()
  assert.equal(new URL(page.url()).pathname, `/w/1/apps/${spaceId}-${appId}`)
  assert.equal(await page.getByRole('button', { name: 'New expense' }).count(), 0)
  assert.equal(await page.getByRole('link', { name: 'Open in taskto.ai' }).count(), 0)
  await context.setOffline(false)
})

scenario(
  'Settings opens with no connection although it was never visited, from the installed shell’s cache',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    await page.goto('/w/1/home')
    await page.waitForFunction(() => navigator.serviceWorker.ready.then(() => true), null, { timeout: 15_000 })
    await page.reload()

    const settingsChunk = /\/assets\/SettingsPage-[^/]+\.js$/
    const asked = []
    page.on('request', (request) => settingsChunk.test(request.url()) && asked.push(request.url()))
    const cached = await page.evaluate(async () => {
      const names = await caches.keys()
      const urls = []
      for (const name of names) for (const request of await (await caches.open(name)).keys()) urls.push(request.url)
      return urls
    })
    assert.ok(
      cached.some((url) => settingsChunk.test(url)),
      'the settings chunk is in the shell cache',
    )
    assert.equal(asked.length, 0, 'a visit that never opens Settings does not ask for its chunk')

    await context.setOffline(true)
    const nav = page.getByRole('navigation', { name: 'Sections' })
    await nav.getByRole('link', { name: 'Settings', exact: true }).click()
    await page.getByRole('navigation', { name: 'Settings' }).getByRole('link', { name: 'Profile' }).waitFor()
    assert.equal(new URL(page.url()).pathname, '/w/1/settings')
    assert.equal(await page.getByText(/This page couldn.t be shown/).count(), 0)
    assert.ok(asked.length > 0, 'the chunk was fetched when Settings opened')

    await page.getByRole('navigation', { name: 'Settings' }).getByRole('link', { name: 'About' }).click()
    await page.waitForURL(/\/w\/1\/settings\/about$/)
    await context.setOffline(false)
  },
)

scenario(
  'a settings address opened cold with no connection draws the offline shell and keeps the address',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    await page.waitForFunction(() => navigator.serviceWorker.ready.then(() => true), null, { timeout: 15_000 })
    await page.reload()
    await context.setOffline(true)
    await page.goto('/w/1/admin/members')
    await page.getByRole('heading', { name: 'Offline', exact: true }).waitFor()
    assert.equal(new URL(page.url()).pathname, '/w/1/admin/members')
    await context.setOffline(false)
  },
)
