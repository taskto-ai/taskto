import assert from 'node:assert/strict'
import { newTab, uninterceptedScenario as scenario, setUp } from '../support.mjs'

const LINE = 'You’re offline. Changes can’t be saved until you’re back.'
const SAVE_FAILED = /could not be saved/

const homeTop = (page) =>
  page
    .getByRole('navigation', { name: 'Sections' })
    .getByRole('link', { name: 'Home', exact: true })
    .evaluate((el) => el.getBoundingClientRect().top)

scenario('a page group shows one offline line under the top of the page and drops it when back online', async (s) => {
  const { page, context } = s
  await setUp(s)
  for (const [path, heading] of [
    ['conversations', 'Conversations'],
    ['boards', null],
    ['knowledge', 'Files & Docs'],
    ['settings/profile', null],
  ]) {
    await page.goto(`/w/1/${path}`)
    await page.getByRole('navigation', { name: 'Sections' }).waitFor()
    if (heading) await page.getByRole('heading', { level: 1, name: heading }).waitFor()
    await page.locator('.desk-pane').first().waitFor()
    assert.equal(await page.getByText(LINE).count(), 0, `${path}: no line while online`)
    const before = await homeTop(page)
    await context.setOffline(true)
    await page.getByText(LINE).waitFor()
    assert.equal(await page.getByText(LINE).count(), 1, `${path}: one line`)
    const line = await page.locator('.ui-shell-offline').boundingBox()
    const main = await page.locator('.ui-shell-main').boundingBox()
    assert.ok(Math.abs(line.y + line.height - main.y) < 1, `${path}: the line sits directly above the page`)
    assert.equal(await homeTop(page), before, `${path}: the sidebar does not move`)
    await context.setOffline(false)
    await page.getByText(LINE).waitFor({ state: 'detached' })
  }
})

scenario('a card that cannot be added offline keeps its title and its error goes when back online', async (s) => {
  const { page, context } = s
  await setUp(s)
  await page.getByRole('link', { name: 'Boards', exact: true }).click()
  await page.getByRole('button', { name: 'Add a card to To do' }).click()
  await page.getByLabel('Title').fill('Pay the invoice')
  await context.setOffline(true)
  await page.getByText(LINE).waitFor()
  await page.getByRole('button', { name: 'Add', exact: true }).click()
  await page
    .getByRole('alert')
    .getByText(/Can’t reach the server/)
    .waitFor()
  assert.equal(await page.getByLabel('Title').inputValue(), 'Pay the invoice')
  await context.setOffline(false)
  await page.getByText(LINE).waitFor({ state: 'detached' })
  await page.getByRole('alert').waitFor({ state: 'detached' })
  assert.equal(await page.getByLabel('Title').inputValue(), 'Pay the invoice')
  await page.getByRole('button', { name: 'Add', exact: true }).click()
  await page
    .getByRole('region', { name: 'To do' })
    .getByRole('button', { name: /^Pay the invoice/ })
    .waitFor()
})

scenario('a desk layout that cannot be saved offline raises no toast and is saved when back online', async (s) => {
  const { page, context } = s
  await setUp(s)
  await page.getByRole('link', { name: 'Boards', exact: true }).click()
  await page.getByRole('button', { name: 'Add a card to To do' }).waitFor()
  await context.setOffline(true)
  await page.getByText(LINE).waitFor()
  await newTab(page)
  await page.waitForTimeout(2500)
  assert.equal(await page.getByText(SAVE_FAILED).count(), 0, 'no save-failed toast while offline')
  const saved = page.waitForResponse((r) => r.request().method() === 'PUT' && r.url().includes('/layout') && r.ok())
  await context.setOffline(false)
  await saved
  assert.equal(await page.getByText(SAVE_FAILED).count(), 0)
})

scenario(
  'on a phone the offline line sits under the app bar and fits the screen',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    await page.getByRole('banner', { name: 'App bar' }).waitFor()
    await context.setOffline(true)
    const line = page.locator('.ui-shell-offline')
    await line.waitFor()
    const bar = await page.getByRole('banner', { name: 'App bar' }).boundingBox()
    const box = await line.boundingBox()
    assert.ok(Math.abs(box.y - (bar.y + bar.height)) < 1, 'directly under the app bar')
    assert.ok(box.x >= 0 && box.x + box.width <= 390, 'inside the screen')
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), 'nothing wider')
    await context.setOffline(false)
    await line.waitFor({ state: 'detached' })
  },
  { viewport: { width: 390, height: 844 }, touch: true },
)
