import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import JSZip from 'jszip'
import { owner, scenario, setUp } from '../support.mjs'

scenario('local problem reports ask first and include server health only by choice', async (s) => {
  const { page } = s
  await setUp(s)
  await page.goto('/w/1/home?token=fake-secret')
  const requests = []
  page.on('request', (request) => {
    if (request.url().includes('/diagnostics') || request.postData()?.includes('diagnostics.json'))
      requests.push(request.method())
  })
  async function open() {
    await page.getByRole('button', { name: `Account: ${owner.name}` }).click()
    await page.getByRole('menuitem', { name: 'Report a problem' }).click()
    return page.getByRole('alertdialog')
  }
  const dialog = await open()
  await dialog.getByRole('checkbox').check()
  await dialog.getByRole('button', { name: 'Cancel' }).click()
  assert.deepEqual(requests, [])
  for (const server of [false, true]) {
    await open()
    const box = dialog.getByRole('checkbox')
    assert.equal(await box.isChecked(), false)
    if (server) await box.check()
    assert.deepEqual(requests, [])
    const download = page.waitForEvent('download')
    await dialog.getByRole('button', { name: 'Download ZIP' }).click()
    const file = await download
    assert.equal(file.suggestedFilename(), 'taskto-diagnostics.zip')
    const zip = await JSZip.loadAsync(await readFile(await file.path()))
    assert.deepEqual(Object.keys(zip.files), ['diagnostics.json'])
    const text = await zip.file('diagnostics.json').async('string')
    assert.ok(!text.includes(owner.email) && !text.includes('fake-secret'))
    const report = JSON.parse(text)
    assert.equal(report.section, 'home')
    assert.equal(report.browser.family, 'chromium')
    assert.deepEqual(report.server, server ? { database_reachable: true, agent: 'off', backup: 'none' } : undefined)
    assert.deepEqual(requests, server ? ['GET'] : [])
  }
})
