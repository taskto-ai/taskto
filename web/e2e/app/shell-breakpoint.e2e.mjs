import assert from 'node:assert/strict'
import { deskReady, scenario, setUp, splitFromMenu } from '../support.mjs'

const TYPED = 'Quotes for three options at once'
const SETTLE_MS = 600

async function settle(page, width) {
  await page.setViewportSize({ width, height: 900 })
  await page.waitForTimeout(SETTLE_MS)
}

async function assertIntact(page, dialog, field, marker) {
  await dialog.waitFor()
  assert.equal(await dialog.evaluate((el) => el.open && el.matches(':modal')), true, 'the dialog is still modal')
  assert.equal(await field.inputValue(), TYPED, 'the typed text is kept')
  assert.equal(await page.evaluate(() => document.querySelectorAll('dialog[open]').length), 1)
  assert.equal(await marker.evaluate((el) => el.isConnected), true, 'the page is the node that was there')
}

scenario('a dialog and its typed text survive crossing the wide breakpoint both ways', async (s) => {
  const { page } = s
  await setUp(s)
  await page.setViewportSize({ width: 1280, height: 900 })
  await page.goto('/w/1/settings/skills')
  await page.getByRole('heading', { name: 'Your skills', level: 1 }).waitFor()
  await page.getByRole('button', { name: 'New skill' }).first().click()
  const dialog = page.getByRole('dialog', { name: 'New skill' })
  const field = dialog.getByLabel('Title')
  await field.fill(TYPED)
  const marker = await dialog.elementHandle()

  for (const width of [700, 1280, 820, 1100, 390, 1280]) {
    await settle(page, width)
    await assertIntact(page, dialog, field, marker)
  }

  await field.press('End')
  await page.keyboard.type('!')
  assert.equal(await field.inputValue(), `${TYPED}!`)
  await dialog.getByRole('button', { name: 'Cancel' }).click()
  await dialog.waitFor({ state: 'detached' })
})

scenario('the focused pane keeps its page when a two-pane desk crosses the breakpoint', async (s) => {
  const { page } = s
  await setUp(s)
  await page.setViewportSize({ width: 1280, height: 900 })
  await page.goto('/w/1/home')
  await deskReady(page)
  await splitFromMenu(page)
  await page.locator('.desk-pane').nth(1).waitFor()
  await page.waitForTimeout(1500)
  await page.goto('/w/1/settings/skills')
  await page.getByRole('heading', { name: 'Your skills', level: 1 }).waitFor()
  assert.equal(await page.locator('.desk-pane').count(), 2, 'two panes are drawn')
  await page.getByRole('button', { name: 'New skill' }).first().click()
  const dialog = page.getByRole('dialog', { name: 'New skill' })
  const field = dialog.getByLabel('Title')
  await field.fill(TYPED)
  const marker = await dialog.elementHandle()

  await settle(page, 700)
  await assertIntact(page, dialog, field, marker)
  assert.equal(await page.locator('.desk-narrow').count(), 1, 'the narrow desk is drawn')
  await settle(page, 1280)
  await assertIntact(page, dialog, field, marker)
  assert.equal(await page.locator('.desk-grid').count(), 1, 'the wide desk is drawn')
  assert.equal(await page.locator('.desk-pane').count(), 2, 'both panes are back')
})
