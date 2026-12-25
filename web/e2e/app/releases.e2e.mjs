import assert from 'node:assert/strict'
import { api, scenario, setUp } from '../support.mjs'

scenario('Home offers the running release once and About retains the approved text', async (s) => {
  const { page, context } = s
  await setUp(s)
  const { notes } = await api(context, 'GET', '/api/workspaces/1/releases')
  if (process.env.TASKTO_WEB_E2E_RELEASE) {
    assert.deepEqual(notes, [
      { version: process.env.TASKTO_WEB_E2E_RELEASE, highlights: { en: 'Approved highlights.' } },
    ])
  } else {
    assert.deepEqual(notes, [])
  }
  await page.goto('/w/1/home')
  await page.getByRole('heading', { name: 'Home', exact: true }).waitFor()
  const read = page.getByRole('button', { name: 'See what changed' })
  if (!notes.length) {
    assert.equal(await read.count(), 0)
    assert.deepEqual((await api(context, 'GET', '/api/workspaces/1/releases?history')).notes, [])
    return
  }
  const note = notes[0]
  await read.click()
  const dialog = page.getByRole('dialog', { name: `What’s new in ${note.version}` })
  assert.equal(await dialog.locator('.ui-release-text').textContent(), note.highlights.en)
  await page.keyboard.press('Escape')
  await page
    .locator('.ui-checklist-actions', { has: read })
    .getByRole('button', { name: 'Got it', exact: true })
    .click()
  await read.waitFor({ state: 'hidden' })
  await page.reload()
  await page.getByRole('heading', { name: 'Home', exact: true }).waitFor()
  assert.equal(await read.count(), 0)
  assert.deepEqual((await api(context, 'GET', '/api/workspaces/1/releases')).notes, [])
  await page.goto('/w/1/settings/about')
  await page.getByText(`What’s new in ${note.version}`, { exact: true }).click()
  assert.equal(await page.locator('.settings-release .ui-release-text').textContent(), note.highlights.en)
})
