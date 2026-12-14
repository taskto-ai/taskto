import assert from 'node:assert/strict'
import { api, scenario, setUp } from '../support.mjs'

for (const viewport of [
  { width: 1280, height: 900 },
  { width: 390, height: 844 },
]) {
  scenario(
    `My files and Library have separate navigation at ${viewport.width}px`,
    async (s) => {
      const { page, context } = s
      await setUp(s)
      const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
      const mine = spaces.find((space) => space.kind === 'private')
      const privateDocs = `/api/workspaces/1/spaces/${mine.id}/docs`
      const attachment = 'attachments/2026-12-06/budget.md'
      await api(context, 'PUT', `${privateDocs}/${attachment}`, { content: '# Budget attachment' })
      await api(context, 'PUT', `${privateDocs}/wiki.md`, { content: '# Wiki document' })
      await page.goto('/w/1/home')
      const open = async (name) => {
        if (viewport.width < 500) await page.getByRole('button', { name: 'Open the menu' }).click()
        await page.getByRole('navigation', { name: 'Sections' }).getByRole('link', { name, exact: true }).click()
      }
      await open('My files')
      await page.getByRole('heading', { name: 'My files' }).waitFor()
      await page.getByRole('button', { name: 'Chat uploads', exact: true }).click()
      await page.getByRole('button', { name: '2026-12-06', exact: true }).click()
      await page.getByRole('link', { name: 'budget.md' }).waitFor()
      assert.equal(await page.getByRole('link', { name: 'wiki.md' }).count(), 0)

      await open('Library')
      await page.getByRole('heading', { name: 'Library', exact: true }).waitFor()
      await page.getByRole('button', { name: /^wiki\.md/ }).waitFor()
      assert.equal(await page.getByRole('button', { name: /^attachments/ }).count(), 0)

      await page.goto(`/w/1/knowledge/${encodeURIComponent(`${mine.id}:${attachment}`)}`)
      await page.waitForURL(`**/files/${encodeURIComponent(`${mine.id}:${attachment}`)}`)
      await page.getByRole('heading', { name: 'Budget attachment' }).waitFor()
    },
    { viewport, touch: viewport.width < 500 },
  )
}

scenario('deep provider folders stay browsable and browser Back restores the previous folder', async (s) => {
  const { page, context } = s
  await setUp(s)
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const space = spaces.find((candidate) => candidate.kind === 'private')
  await page.route(`**/api/workspaces/1/spaces/${space.id}/integrations`, (route) =>
    route.fulfill({ json: { integrations: [{ id: 777, display_name: 'Drive', kind: 'files', status: 'active' }] } }),
  )
  const longName = '資料😀'.repeat(35)
  await page.route('**/api/workspaces/1/files/777/items?*', (route) => {
    const folder = new URL(route.request().url()).searchParams.get('folder')
    const items =
      folder === 'root'
        ? [{ id: 'first', name: longName, kind: 'folder', size: null, modifiedAt: '' }]
        : folder === 'first'
          ? [{ id: 'second', name: 'Nested folder', kind: 'folder', size: null, modifiedAt: '' }]
          : [{ id: 'third', name: 'Deep document', kind: 'doc', size: null, modifiedAt: '' }]
    return route.fulfill({ json: { items, next: '' } })
  })
  const png = Buffer.from(
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
    'base64',
  )
  await page.route('**/api/workspaces/1/files/777/items/third/content', (route) =>
    route.fulfill({ contentType: 'image/png', body: png }),
  )
  await page.goto('/w/1/files')
  await page.getByRole('link', { name: 'Drive' }).click()
  await page.getByRole('button', { name: longName, exact: true }).click()
  await page.getByRole('button', { name: 'Nested folder', exact: true }).click()
  const document = page.getByRole('button', { name: 'Deep document', exact: true })
  await page.setViewportSize({ width: 1920, height: 1080 })
  await document.click()
  const preview = page.getByRole('region', { name: 'File preview' }).getByRole('img', { name: 'Deep document' })
  await preview.waitFor()
  const listingWidth = await page.locator('.files-browser > .ui-rows').evaluate((el) => el.clientWidth)
  const previewWidth = await preview.evaluate((el) => el.clientWidth)
  assert.ok(listingWidth <= 1040 && previewWidth > listingWidth, 'the file preview can use the whole pane')
  assert.ok(new TextEncoder().encode(new URL(page.url()).pathname).length <= 512)
  await page.goBack()
  await page.getByRole('button', { name: 'Nested folder', exact: true }).waitFor()
  await page.reload()
  await page.getByRole('button', { name: 'Nested folder', exact: true }).waitFor()

  await page.addInitScript(() => {
    const setItem = Storage.prototype.setItem
    Storage.prototype.setItem = function (key, value) {
      if (key.startsWith('taskto:files:folders:')) throw new DOMException('Storage is unavailable', 'SecurityError')
      return setItem.call(this, key, value)
    }
  })
  await page.goto('/w/1/files')
  await page.getByRole('link', { name: 'Drive' }).click()
  await page.getByRole('button', { name: longName, exact: true }).click()
  await page.getByRole('button', { name: 'Nested folder', exact: true }).click()
  await page.getByRole('button', { name: 'Deep document', exact: true }).waitFor()
  await page.getByRole('navigation', { name: 'Folders' }).getByRole('button', { name: longName }).click()
  await page.getByRole('button', { name: 'Nested folder', exact: true }).waitFor()
})

scenario(
  'on a phone Back from a recent document focuses the shared space overview',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    await api(context, 'POST', '/api/workspaces/1/spaces', { name: 'Research' })
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((candidate) => candidate.name === 'Research')
    await api(context, 'PUT', `/api/workspaces/1/spaces/${space.id}/docs/findings.md`, { content: '# Findings' })

    await page.goto(`/w/1/knowledge/${space.id}`)
    const overview = page.getByRole('heading', { name: 'Research', exact: true })
    await page
      .getByRole('region', { name: 'Recently changed' })
      .getByRole('button', { name: /findings\.md/ })
      .click()
    await page.getByRole('button', { name: 'Back to the documents' }).click()
    await overview.waitFor()
    await page.waitForFunction(() => document.activeElement?.hasAttribute('data-landing-title'))
  },
  { viewport: { width: 390, height: 844 }, touch: true },
)
