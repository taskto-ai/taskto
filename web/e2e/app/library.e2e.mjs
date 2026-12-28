import assert from 'node:assert/strict'
import { api, scenario, setUp } from '../support.mjs'

for (const viewport of [
  { width: 1280, height: 900 },
  { width: 390, height: 844 },
]) {
  scenario(
    `My files opens from Files & Docs and keeps its own files at ${viewport.width}px`,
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
      await open('Files & Docs')
      await page
        .getByRole('navigation', { name: 'My files and connected sources' })
        .getByRole('link', { name: 'My files' })
        .click()
      await page.getByRole('heading', { name: 'My files' }).waitFor()
      const documents = page.getByRole('list', { name: 'Documents' })
      if (viewport.width > 500) {
        await documents.getByRole('button', { name: /^wiki\.md/ }).click()
        await page.getByRole('heading', { name: 'Wiki document' }).waitFor()
        await page.goBack()
        await page.getByRole('heading', { name: 'My files' }).waitFor()
        await documents.waitFor()
      } else assert.equal(await documents.isVisible(), false)
      await page.getByRole('button', { name: 'Chat uploads', exact: true }).click()
      await page.getByRole('button', { name: '2026-12-06', exact: true }).click()
      await page.getByRole('link', { name: 'budget.md' }).waitFor()
      assert.equal(await page.getByRole('link', { name: 'wiki.md' }).count(), 0)

      await open('Files & Docs')
      await page.getByRole('heading', { name: 'Files & Docs', exact: true }).waitFor()
      await documents.getByRole('button', { name: /^wiki\.md/ }).waitFor()
      if (viewport.width > 500) {
        const recent = page.getByRole('region', { name: 'Recent files' })
        await recent.getByRole('button', { name: /wiki\.md.*Viewed/ }).waitFor()
      }
      assert.equal(await page.getByRole('button', { name: /^attachments/ }).count(), 0)

      await page.goto(`/w/1/knowledge/${encodeURIComponent(`${mine.id}:${attachment}`)}`)
      await page.waitForURL(`**/files/${encodeURIComponent(`${mine.id}:${attachment}`)}`)
      await page.getByRole('heading', { name: 'Budget attachment' }).waitFor()
    },
    { viewport, touch: viewport.width < 500 },
  )
}

for (const viewport of [
  { width: 1280, height: 900 },
  { width: 390, height: 844 },
]) {
  scenario(
    `a file dropped on the empty space below the list in My files is uploaded at ${viewport.width}px`,
    async (s) => {
      const { page } = s
      await setUp(s)
      await page.goto('/w/1/files')
      const drop = async (name) => {
        const target = await page.evaluateHandle(() => {
          const box = document.querySelector('.files-page').getBoundingClientRect()
          return document.elementFromPoint(box.x + box.width / 2, box.bottom - 60)
        })
        const transfer = await page.evaluateHandle((file) => {
          const data = new DataTransfer()
          data.items.add(new File(['dropped'], file))
          return data
        }, name)
        await target.dispatchEvent('dragover', { dataTransfer: transfer })
        await target.dispatchEvent('drop', { dataTransfer: transfer })
        await page.getByRole('link', { name }).waitFor()
      }
      await page.getByText('No files here yet').waitFor()
      await drop('first.txt')
      await drop('second.txt')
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
  await page.route('**/api/workspaces/1/files/777/items', (route) => {
    assert.equal(route.request().method(), 'POST')
    const { folder } = route.request().postDataJSON()
    const items =
      folder === 'root'
        ? [{ id: 'first', name: longName, kind: 'folder', size: null, modifiedAt: '' }]
        : folder === 'first'
          ? [{ id: 'second', name: 'Nested folder', kind: 'folder', size: null, modifiedAt: '' }]
          : [
              { id: 'third', name: 'Deep document', kind: 'doc', size: null, modifiedAt: '' },
              ...Array.from({ length: 50 }, (_, i) => ({
                id: String(i),
                name: `Report ${i}`,
                kind: 'doc',
                size: null,
                modifiedAt: '',
              })),
            ]
    return route.fulfill({ json: { items, next: '' } })
  })
  const png = Buffer.from(
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
    'base64',
  )
  await page.route('**/api/workspaces/1/files/777/items/third/content', (route) => {
    assert.equal(route.request().method(), 'POST')
    return route.fulfill({ contentType: 'image/png', body: png })
  })
  await page.goto('/w/1/files')
  await page.getByRole('link', { name: 'Drive' }).click()
  await page.getByRole('button', { name: longName, exact: true }).click()
  await page.getByRole('button', { name: 'Nested folder', exact: true }).click()
  const document = page.getByRole('button', { name: 'Deep document', exact: true })
  await page.setViewportSize({ width: 1920, height: 1080 })
  await document.click()
  const preview = page.getByRole('region', { name: 'File preview' }).getByRole('img', { name: 'Deep document' })
  await preview.waitFor()
  const listing = page.locator('.files-list')
  const pane = page.locator('.files-preview')
  const listBox = await listing.boundingBox()
  const previewBox = await pane.boundingBox()
  assert.ok(previewBox.x >= listBox.x + listBox.width && previewBox.width > listBox.width)
  assert.ok(Math.abs(previewBox.y - listBox.y) < 1)
  assert.equal(await document.getAttribute('aria-current'), 'true')
  await page.getByRole('button', { name: 'Report 49', exact: true }).scrollIntoViewIfNeeded()
  const sticky = await pane.boundingBox()
  assert.ok(sticky.y >= 0 && sticky.y + sticky.height <= 1080)
  for (const width of [390, 320]) {
    await page.setViewportSize({ width, height: 844 })
    await page.locator('.desk-narrow .files-preview').waitFor()
    await preview.waitFor()
    const narrow = await listing.boundingBox()
    assert.ok((await pane.boundingBox()).y >= narrow.y + narrow.height)
    assert.ok(await page.locator('.files-page').evaluate((el) => el.scrollWidth <= el.clientWidth))
  }
  await page.setViewportSize({ width: 1920, height: 1080 })
  await page.locator('.desk-grid .files-preview').waitFor()
  await pane.getByRole('button', { name: 'Close preview', exact: true }).click()
  assert.ok(await document.evaluate((el) => el === el.ownerDocument.activeElement))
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
  'on a phone Back from a recent document focuses the team space overview',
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
    await overview.and(page.locator('h1:focus')).waitFor()
  },
  { viewport: { width: 390, height: 844 }, touch: true },
)
