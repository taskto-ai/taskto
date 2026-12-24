import assert from 'node:assert/strict'
import { api, deskReady, scenario, setUp, splitFromMenu } from '../support.mjs'

const viewports = [
  { width: 320, height: 568 },
  { width: 390, height: 844 },
  { width: 844, height: 390 },
  { width: 820, height: 1100 },
  { width: 1280, height: 720 },
  { width: 1440, height: 900 },
  { width: 1920, height: 1080 },
  { width: 2560, height: 1080 },
  { width: 3440, height: 1440 },
]

const libraryPath = (space, file) => `/w/1/knowledge/${encodeURIComponent(`${space}:${file}`)}`
const docURL = (space, file) =>
  `/api/workspaces/1/spaces/${space}/docs/${file.split('/').map(encodeURIComponent).join('/')}`

scenario(
  'My files keeps long filenames and their touch menus together on a phone',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    await page.goto('/w/1/files')
    await page.getByText('No files here yet', { exact: true }).waitFor()
    assert.equal(await page.getByRole('navigation', { name: 'Folders' }).count(), 0)
    await page.locator('.ui-empty').getByRole('button', { name: 'Upload', exact: true }).waitFor()

    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const { id } = spaces.find((space) => space.kind === 'private')
    const name = `${'A-very-long-filename-without-spaces-'.repeat(5)}notes.md`
    await api(context, 'PUT', docURL(id, `attachments/.personal/${name}`), { content: '# Notes' })
    await page.reload()
    const file = page.getByRole('link', { name, exact: true })
    const menu = page.getByRole('button', { name: `Actions for ${name}`, exact: true })
    for (const viewport of viewports.slice(0, 3)) {
      await page.setViewportSize(viewport)
      await file.waitFor()
      const label = await file.boundingBox()
      const button = await menu.boundingBox()
      assert.ok(button.width >= 44 && button.height >= 44, 'the file menu is a 44px touch target')
      assert.ok(button.x + button.width <= viewport.width, 'the file menu fits inside the pane')
      assert.ok(button.y < label.y + label.height, 'the file menu stays alongside the name')
      assert.ok(button.x >= label.x + label.width - 1, 'the file menu and name do not overlap')
    }
    await menu.click()
    await page.getByRole('menuitem', { name: 'Rename or move' }).waitFor()
  },
  { viewport: viewports[0], touch: true },
)

scenario('Files & Docs constrains prose and lets a document table use the pane', async (s) => {
  const { page, context } = s
  await setUp(s)
  const { id } = await api(context, 'POST', '/api/workspaces/1/spaces', { name: 'Research' })
  const paragraph = 'The team compared all six sites before making a decision. '.repeat(30).trim()
  const columns = Array.from({ length: 8 }, (_, i) => `Department and location ${i + 1}`)
  const row = (cells) => `| ${cells.join(' | ')} |`
  const table = [row(columns), row(columns.map(() => '---')), row(columns.map(() => 'Pending review'))].join('\n')
  await api(context, 'PUT', docURL(id, 'notes/findings.md'), { content: `# Findings\n\n${paragraph}\n\n${table}` })
  await page.goto(libraryPath(id, 'notes/findings.md'))
  await page.getByRole('heading', { name: 'Findings', exact: true }).waitFor()
  const prose = page.locator('.kb-doc .ui-prose > p')
  const tableWrap = page.locator('.kb-doc .ui-prose-table')
  for (const viewport of viewports) {
    await page.setViewportSize(viewport)
    // Wait for the document to mount in the destination desk before measuring it.
    const desk = page.locator(viewport.width <= 900 ? '.desk-narrow' : '.desk-pane[data-pane]')
    await desk.locator(prose).waitFor()
    const reading = await prose.boundingBox()
    const tableWidth = await tableWrap.evaluate((el) => ({
      used: el.getBoundingClientRect().width,
      full: el.scrollWidth,
    }))
    const article = await page.locator('.kb-doc').boundingBox()
    const title = page.getByRole('heading', { name: 'findings.md', level: 1, exact: true })
    const headline = await title.boundingBox()
    assert.equal(await page.locator('.kb-frame').getByRole('heading', { level: 1 }).count(), 1)
    assert.equal(headline.x, article.x, 'the document title and content share an edge')
    assert.equal(await page.locator('.kb-doc .ui-page-header-path').getByText('notes', { exact: true }).count(), 1)
    assert.ok(reading.width <= 760 && reading.width <= article.width)
    assert.ok(tableWidth.used <= article.width, `table fits within the pane at ${viewport.width}px`)
    const overflow = await page.locator('.kb-page').evaluate((el) => el.scrollWidth - el.clientWidth)
    assert.equal(overflow, 0, `no sideways page scroll at ${viewport.width}px`)
    if (viewport.width === 320) {
      assert.ok(tableWidth.full > tableWidth.used, 'the table scrolls within itself')
      assert.equal(await tableWrap.evaluate((el) => getComputedStyle(el).overflowX), 'auto')
    }
    if (viewport.width === 3440) assert.ok(tableWidth.used > reading.width, 'the table uses more room than prose')
  }
  await page.setViewportSize(viewports[0])
  await page.locator('.desk-narrow').locator(prose).waitFor()
  await page.evaluate(() => {
    document.documentElement.dir = 'rtl'
    document.documentElement.style.fontSize = '125%'
  })
  await page.getByRole('button', { name: 'Share', exact: true }).click()
  await page.getByRole('dialog', { name: 'Share' }).getByRole('button', { name: 'Copy document link' }).waitFor()
})

scenario(
  'a draft in Files & Docs and its text selection survive a desk pane becoming narrow',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const { id } = spaces.find((space) => space.kind === 'private')
    await api(context, 'PUT', docURL(id, 'notes.md'), { content: '# Field notes' })
    await page.goto(libraryPath(id, 'notes.md'))
    await deskReady(page)
    await splitFromMenu(page)
    await page.locator('.desk-pane').nth(1).waitFor()

    const library = page.locator('.desk-pane').filter({ has: page.locator('.kb-frame') })
    const tree = library.getByRole('list', { name: 'Documents' })
    await tree.waitFor()
    await library.getByRole('button', { name: 'Edit', exact: true }).click()
    const text = library.getByRole('textbox', { name: 'Text', exact: true })
    const draft = '# Field notes\n\nSave this after resizing.'
    await text.fill(draft)
    await text.evaluate((el) => el.setSelectionRange(2, 13))

    await page.setViewportSize({ width: 1280, height: 720 })
    await tree.waitFor({ state: 'hidden' })
    assert.deepEqual(
      await text.evaluate((el) => [el.value, el.selectionStart, el.selectionEnd, el === document.activeElement]),
      [draft, 2, 13, true],
    )
    await library.getByRole('button', { name: 'Save', exact: true }).click()
    await library.getByText('Save this after resizing.').waitFor()
    await library.getByRole('button', { name: 'Share', exact: true }).waitFor()
    await library.getByRole('button', { name: 'Back to the documents' }).click()
    await tree.getByRole('button', { name: /^notes\.md/ }).waitFor()
  },
  { viewport: viewports[6] },
)

scenario(
  'the editor keeps Save and Cancel reachable by keyboard in a short landscape pane',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { id } = await api(context, 'POST', '/api/workspaces/1/spaces', { name: 'Research' })
    await api(context, 'PUT', docURL(id, 'notes.md'), { content: '# Field notes' })
    await page.goto(libraryPath(id, 'notes.md'))
    await page.getByRole('button', { name: 'Edit', exact: true }).click()
    await page.evaluate(() => {
      document.documentElement.dir = 'rtl'
      document.documentElement.style.fontSize = '125%'
    })
    await page.getByRole('textbox', { name: 'Text', exact: true }).fill('New field notes')
    await page.keyboard.press('Tab')
    for (const name of ['Save', 'Cancel']) {
      await page.keyboard.press('Tab')
      const button = page.getByRole('button', { name, exact: true })
      assert.ok(
        await button.evaluate((el) => {
          const box = el.getBoundingClientRect()
          return el === document.activeElement && box.top >= 0 && box.bottom <= innerHeight && box.height >= 44
        }),
        name,
      )
    }
    await page.keyboard.press('Shift+Tab')
    await page.keyboard.press('Enter')
    await page.getByText('New field notes', { exact: true }).waitFor()
  },
  { viewport: viewports[2], touch: true },
)

scenario(
  'a whiteboard grows with its pane, keeps its selection, and has a drawable stage in landscape',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { id } = await api(context, 'POST', '/api/workspaces/1/spaces', { name: 'Research' })
    const name = 'plan.whiteboard.json'
    const board = Buffer.from(
      JSON.stringify({
        version: 1,
        shapes: [{ id: 'meeting', type: 'rect', x: 40, y: 40, w: 100, h: 80, rotation: 0, color: 'teal' }],
      }),
    ).toString('base64')
    await api(context, 'PUT', docURL(id, name), { content_base64: board })
    await page.goto(libraryPath(id, name))
    const stage = page.getByRole('application', { name: /whiteboard’s drawing/ })
    const stageSize = () => stage.evaluate((el) => ({ width: el.clientWidth, height: el.clientHeight }))
    await stage.locator('[data-shape]').waitFor()
    await stage.click({ position: { x: 65, y: 65 } })
    const toolbar = page.getByRole('group', { name: 'Whiteboard tools' })
    const title = page.getByRole('heading', { name: 'plan', level: 1, exact: true })
    assert.equal(await page.locator('.kb-frame').getByRole('heading', { level: 1 }).count(), 1)
    assert.equal((await title.boundingBox()).x, (await toolbar.boundingBox()).x)
    const removeShape = toolbar.getByRole('button', { name: 'Delete', exact: true })
    assert.equal(await removeShape.isEnabled(), true)
    const laptop = await stageSize()
    await page.setViewportSize(viewports.at(-1))
    const wide = await stageSize()
    assert.ok(wide.width > laptop.width * 2)
    assert.ok(wide.height > laptop.height + 500, 'the canvas uses the extra pane height')
    assert.equal(await removeShape.isEnabled(), true, 'the selected shape stays selected while the pane grows')
    await page.setViewportSize(viewports[2])
    // The narrow desk remounts the drawing. Measure it once its shapes are back.
    await page.locator('.desk-narrow').locator(stage).locator('[data-shape]').waitFor()
    const landscape = await stageSize()
    assert.ok(landscape.height >= 200, 'the stage keeps a usable drawing area')
    await page.evaluate(() => {
      document.documentElement.dir = 'rtl'
      document.documentElement.style.fontSize = '125%'
    })
    assert.ok((await stageSize()).height >= 200)
    assert.deepEqual(
      await toolbar.getByRole('button').evaluateAll((buttons) =>
        buttons
          .filter((button) => {
            const box = button.getBoundingClientRect()
            return box.width < 44 || box.height < 44
          })
          .map((button) => button.getAttribute('aria-label')),
      ),
      [],
    )
    await toolbar.getByRole('button', { name: 'Rectangle', exact: true }).click()
    await page.getByRole('button', { name: 'Share', exact: true }).click()
    await page.getByRole('dialog', { name: 'Share' }).waitFor()
  },
  { viewport: viewports[4], touch: true },
)

scenario('the editor previews the draft beside the same textarea whenever both fit', async (s) => {
  const { page, context } = s
  await setUp(s)
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const { id } = spaces.find((space) => space.kind === 'private')
  await api(context, 'PUT', docURL(id, 'draft.md'), { content: '# First' })
  await page.setViewportSize({ width: 1920, height: 1080 })
  await page.goto(libraryPath(id, 'draft.md'))
  await page.getByRole('button', { name: 'Edit', exact: true }).click()
  const area = page.locator('.kb-editor-text')
  const split = page.getByRole('radio', { name: 'Side by side' })
  await split.check()
  await area.fill('# Revised\n\n' + 'Line\n\n'.repeat(100))
  const preview = page.getByRole('region', { name: 'Preview' })
  await preview.getByRole('heading', { name: 'Revised' }).waitFor()
  const left = await area.boundingBox()
  const right = await preview.boundingBox()
  assert.ok(right.x >= left.x + left.width && Math.abs(right.y - left.y) < 1)
  assert.ok(await preview.evaluate((el) => el.scrollHeight > el.clientHeight))
  await area.evaluate((el) => {
    el.focus()
    el.setSelectionRange(200, 204)
    el.scrollTop = 250
  })
  await page.setViewportSize({ width: 1280, height: 900 })
  await split.waitFor({ state: 'detached' })
  assert.equal(await preview.count(), 0)
  await page.setViewportSize({ width: 1920, height: 1080 })
  await preview.getByRole('heading', { name: 'Revised' }).waitFor()
  assert.ok(await split.isChecked())
  assert.deepEqual(
    await area.evaluate((el) => [el === document.activeElement, el.selectionStart, el.selectionEnd, el.scrollTop]),
    [true, 200, 204, 250],
  )
  await page.getByRole('radio', { name: 'Write', exact: true }).check()
  assert.equal(await preview.count(), 0)
})
