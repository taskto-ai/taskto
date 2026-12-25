import assert from 'node:assert/strict'
import JSZip from 'jszip'
import { api, holdReply, scenario, setUp, smallTargets } from '../support.mjs'

scenario(
  'on a phone Files returns to the same nested folder from the document and browser Back',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((candidate) => candidate.kind === 'private')
    const path = 'attachments/.personal/Plans #1/Drafts/plan.md'
    const folder = `/w/1/files/${encodeURIComponent('folder:attachments/.personal/Plans #1/Drafts')}`
    const document = `/w/1/files/${encodeURIComponent(`${space.id}:${path}`)}`
    await api(
      context,
      'PUT',
      `/api/workspaces/1/spaces/${space.id}/docs/attachments/.personal/Plans%20%231/Drafts/plan.md`,
      {
        content: '# Launch plan',
      },
    )
    await page.goto('/w/1/files')
    await page.getByRole('button', { name: /^Plans #1/ }).click()
    await page.getByRole('button', { name: /^Drafts/ }).click()
    await page.waitForURL((url) => url.pathname === folder)
    const link = page.getByRole('link', { name: 'plan.md' })
    await link.click()
    await page.waitForURL((url) => url.pathname === document)
    await page.getByRole('heading', { name: 'Launch plan', exact: true }).waitFor()

    await page.goBack()
    await page.waitForURL((url) => url.pathname === folder)
    await link.click()
    await page.getByRole('button', { name: 'Back to My files' }).click()
    await page.waitForURL((url) => url.pathname === folder)
    await link.waitFor()
  },
  { viewport: { width: 390, height: 844 }, touch: true },
)

scenario('a document is created, edited, shown in its history and restored', async (s) => {
  const { page } = s
  await setUp(s)

  await page.goto('/w/1/knowledge')
  await page.getByText('Nothing in Files & Docs yet.').waitFor()

  await page.getByRole('button', { name: 'New document', exact: true }).click()
  await page.getByLabel('Name', { exact: true }).fill('notes/plan.md')
  await page.getByRole('button', { name: 'Create', exact: true }).click()
  const text = page.getByLabel('Edit the document').getByLabel('Text')
  await text.fill('# Plan\n\nFirst version of the plan.')
  await page.getByLabel('What changed (optional)').fill('first draft')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await page.getByText('First version of the plan.').waitFor()

  const tree = page.getByRole('list', { name: 'Documents' })
  await tree.getByRole('button', { name: /^plan\.md/ }).waitFor()
  await page.reload()
  await page.getByText('First version of the plan.').waitFor()

  await page.getByRole('button', { name: 'Edit', exact: true }).click()
  await page.getByLabel('Edit the document').getByLabel('Text').fill('# Plan\n\nSecond version of the plan.')
  await page.getByLabel('What changed (optional)').fill('second draft')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await page.getByText('Second version of the plan.').waitFor()

  await page.getByRole('button', { name: 'History', exact: true }).click()
  const history = page.getByRole('region', { name: 'History' })
  await history.getByText('second draft').waitFor()
  await history.getByText('first draft').waitFor()
  const versions = history.getByRole('list', { name: 'History' }).getByRole('listitem')
  assert.equal(await versions.count(), 3)
  assert.match(await versions.first().textContent(), /Owner/)

  await versions.filter({ hasText: 'second draft' }).getByRole('button', { name: 'Changes' }).click()
  const diff = history.getByRole('region', { name: /^Changes on/ })
  await diff.locator('ins', { hasText: 'Second' }).waitFor()
  await diff.locator('del', { hasText: 'First' }).waitFor()

  await versions.filter({ hasText: 'first draft' }).getByRole('button', { name: 'Compare with current' }).click()
  const compared = history.getByRole('region', { name: /compared with the current version$/ })
  await compared.locator('ins', { hasText: 'Second' }).waitFor()
  await compared.getByRole('button', { name: 'Restore this version' }).waitFor()

  await versions.filter({ hasText: 'first draft' }).getByRole('button', { name: 'Restore this version' }).click()
  await page
    .getByRole('alertdialog', { name: 'Restore this version?' })
    .getByRole('button', { name: 'Restore this version' })
    .click()
  await page.getByText('First version of the plan.').waitFor()
  await page.getByRole('button', { name: 'History', exact: true }).click()
  await page
    .getByRole('region', { name: 'History' })
    .getByRole('list', { name: 'History' })
    .getByRole('listitem')
    .nth(3)
    .waitFor()
})

async function newDocumentWithEditorHeld({ page, context }) {
  await page.goto('/w/1/knowledge')
  await page.getByText('Nothing in Files & Docs yet.').waitFor()
  const doc = await holdReply(page, 'GET', (url) => url.pathname.endsWith('/docs/notes/plan.md'))
  const visual = await holdReply(page, 'GET', (url) => /\/VisualEditor-[^/]+\.js$/.test(url.pathname))
  await page.getByRole('button', { name: 'New document', exact: true }).click()
  await page.getByLabel('Name', { exact: true }).fill('notes/plan.md')
  await page.getByRole('button', { name: 'Create', exact: true }).click()
  await doc.waitForHeld()
  assert.equal(await page.getByLabel('Edit the document').count(), 0, 'no editor before the document has arrived')
  doc.release()
  await visual.waitForHeld()
  const form = page.getByLabel('Edit the document')
  const text = form.getByLabel('Text')
  await text.waitFor()
  assert.equal(await text.evaluate((el) => el === document.activeElement), true, 'a person can type at once')
  const saved = async () => {
    const done = page.waitForResponse((r) => r.request().method() === 'PUT' && r.url().endsWith('/docs/notes/plan.md'))
    await form.getByRole('button', { name: 'Save', exact: true }).click()
    assert.equal((await done).status(), 200)
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((s) => s.kind === 'private')
    return (await api(context, 'GET', `/api/workspaces/1/spaces/${space.id}/docs/notes/plan.md`)).content
  }
  const visualArrived = async () => {
    const arrived = page.waitForEvent('requestfinished', (r) => /\/VisualEditor-[^/]+\.js$/.test(r.url()))
    visual.release()
    const code = (await arrived).url()
    await page.evaluate((url) => import(url).then(() => new Promise(requestAnimationFrame)), code)
  }
  return { form, text, saved, visual, visualArrived }
}

scenario(
  'the first words typed in a new document are kept when its reply and the visual editor come late',
  async (s) => {
    const { page } = s
    await setUp(s)
    const { text, saved, visualArrived } = await newDocumentWithEditorHeld(s)
    await page.keyboard.press('ControlOrMeta+A')
    await page.keyboard.type('My first')
    await visualArrived()
    await page.keyboard.type(' words, typed at once.')
    assert.equal(await text.inputValue(), 'My first words, typed at once.')
    assert.equal(await saved(), 'My first words, typed at once.')
  },
  { contextOptions: { serviceWorkers: 'block' } },
)

scenario(
  'text selected in a new document before the visual editor arrives is what the next words replace',
  async (s) => {
    const { page } = s
    await setUp(s)
    const { saved, visualArrived } = await newDocumentWithEditorHeld(s)
    await page.keyboard.press('ControlOrMeta+A')
    await visualArrived()
    await page.keyboard.type('Written over')
    assert.equal(await saved(), 'Written over')
  },
  { contextOptions: { serviceWorkers: 'block' } },
)

scenario(
  'words typed and undone before the visual editor arrives can still be redone',
  async (s) => {
    const { page } = s
    await setUp(s)
    const { text, saved, visualArrived } = await newDocumentWithEditorHeld(s)
    const before = await text.evaluate((el) => [el.value, el.selectionStart, el.selectionEnd])
    await page.keyboard.type('x')
    await page.keyboard.press('ControlOrMeta+Z')
    assert.deepEqual(await text.evaluate((el) => [el.value, el.selectionStart, el.selectionEnd]), before)
    await visualArrived()
    await page.keyboard.press('ControlOrMeta+Shift+Z')
    assert.equal(await saved(), 'x# plan\n')
  },
  { contextOptions: { serviceWorkers: 'block' } },
)

scenario(
  'a new document that nobody has typed in opens in the visual editor when it arrives, ready to type',
  async (s) => {
    const { page } = s
    await setUp(s)
    const { form, saved, visual } = await newDocumentWithEditorHeld(s)
    visual.release()
    await form.locator('.ProseMirror:focus').waitFor()
    await page.keyboard.press('End')
    await page.keyboard.type(' of the year')
    assert.equal(await saved(), '# plan of the year\n')
  },
  { contextOptions: { serviceWorkers: 'block' } },
)

async function wordFile(heading, cell) {
  const zip = new JSZip()
  zip.file(
    '[Content_Types].xml',
    '<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>',
  )
  zip.file(
    '_rels/.rels',
    '<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>',
  )
  zip.file(
    'word/document.xml',
    `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:rPr><w:b/></w:rPr><w:t>${heading}</w:t></w:r></w:p><w:tbl><w:tr><w:tc><w:p><w:r><w:t>${cell}</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>Signed</w:t></w:r></w:p></w:tc></w:tr></w:tbl><w:sectPr/></w:body></w:document>`,
  )
  return zip.generateAsync({ type: 'nodebuffer' })
}

scenario('a Word file is previewed in its sandboxed frame, and so is an older version of it', async (s) => {
  const { page, context, messages } = s
  await setUp(s)
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const space = spaces.find((x) => x.kind === 'private')
  const url = `/api/workspaces/1/spaces/${space.id}/docs/contract.docx`
  const put = async (path, bytes) => {
    const res = await context.request.fetch(path, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/octet-stream' },
      data: bytes,
    })
    assert.ok(res.ok(), `PUT ${path}: ${res.status()} ${await res.text()}`)
  }
  await put(url, await wordFile('Draft agreement', 'Acme'))
  const { version } = await api(context, 'GET', url)
  await put(`${url}?base_version=${version}`, await wordFile('Master agreement', 'Globex'))

  await page.goto('/w/1/knowledge')
  await page
    .getByRole('list', { name: 'Documents' })
    .getByRole('button', { name: /^contract\.docx/ })
    .click()

  const frame = page.getByTitle('Preview of contract.docx')
  await frame.waitFor()
  assert.equal(await frame.getAttribute('sandbox'), 'allow-same-origin')
  const inside = page.frameLocator('iframe[title="Preview of contract.docx"]')
  await inside.getByText('Master agreement').waitFor()
  await inside.locator('table').getByText('Globex').waitFor()
  assert.equal(await inside.locator('script').count(), 0)
  await page.getByRole('link', { name: 'Download' }).waitFor()

  await page.getByRole('button', { name: 'History', exact: true }).click()
  const history = page.getByRole('region', { name: 'History' })
  const versions = history.getByRole('list', { name: 'History' }).getByRole('listitem')
  await versions.nth(1).getByRole('button', { name: 'View' }).click()
  const older = history.locator('.kb-version').getByTitle('Preview of contract.docx')
  await older.waitFor()
  await history.locator('.kb-version').frameLocator('iframe').getByText('Draft agreement').waitFor()

  assert.deepEqual(
    messages.filter((m) => !m.includes('Blocked script execution in')),
    [],
  )
})

const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
  'base64',
)

async function slidesFile() {
  const zip = new JSZip()
  const p = 'http://schemas.openxmlformats.org/presentationml/2006/main'
  const a = 'http://schemas.openxmlformats.org/drawingml/2006/main'
  const r = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships'
  const pkg = 'http://schemas.openxmlformats.org/package/2006/relationships'
  const slide = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide'
  const notes = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships/notesSlide'
  const one = (title, bullet) =>
    `<?xml version="1.0" encoding="UTF-8"?><pxx:sld xmlns:pxx="${p}" xmlns:dml="${a}"><pxx:cSld><pxx:spTree><pxx:sp><pxx:nvSpPr><pxx:nvPr><pxx:ph type="title"/></pxx:nvPr></pxx:nvSpPr><pxx:txBody><dml:p><dml:r><dml:t>${title}</dml:t></dml:r></dml:p></pxx:txBody></pxx:sp><pxx:sp><pxx:nvSpPr><pxx:nvPr><pxx:ph type="body"/></pxx:nvPr></pxx:nvSpPr><pxx:txBody><dml:p><dml:r><dml:t>${bullet}</dml:t></dml:r></dml:p></pxx:txBody></pxx:sp></pxx:spTree></pxx:cSld></pxx:sld>`
  zip.file('docProps/thumbnail.png', PNG)
  zip.file('ppt/slides/slide2.xml', one('Opening', 'Ship the outline'))
  zip.file('ppt/slides/slide1.xml', one('Close', 'Questions'))
  zip.file(
    'ppt/slides/_rels/slide2.xml.rels',
    `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="${pkg}"><Relationship Id="n1" Type="${notes}" Target="../notesSlides/notesSlide2.xml"/></Relationships>`,
  )
  zip.file(
    'ppt/notesSlides/notesSlide2.xml',
    `<?xml version="1.0" encoding="UTF-8"?><pxx:notes xmlns:pxx="${p}" xmlns:dml="${a}"><pxx:cSld><pxx:spTree><pxx:sp><pxx:nvSpPr><pxx:nvPr><pxx:ph type="body"/></pxx:nvPr></pxx:nvSpPr><pxx:txBody><dml:p><dml:r><dml:t>Say this aloud</dml:t></dml:r></dml:p></pxx:txBody></pxx:sp></pxx:spTree></pxx:cSld></pxx:notes>`,
  )
  zip.file(
    'ppt/presentation.xml',
    `<?xml version="1.0" encoding="UTF-8"?><pxx:presentation xmlns:pxx="${p}" xmlns:rel="${r}"><pxx:sldIdLst><pxx:sldId id="256" rel:id="rId2"/><pxx:sldId id="257" rel:id="rId3"/></pxx:sldIdLst></pxx:presentation>`,
  )
  zip.file(
    'ppt/_rels/presentation.xml.rels',
    `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="${pkg}"><Relationship Id="rId3" Type="${slide}" Target="slides/slide1.xml"/><Relationship Id="rId2" Type="${slide}" Target="slides/slide2.xml"/></Relationships>`,
  )
  return zip.generateAsync({ type: 'nodebuffer' })
}

scenario('a PowerPoint file shows its cover and each slide’s text, and older formats stay download-only', async (s) => {
  const { page, context, messages } = s
  await setUp(s)
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const space = spaces.find((x) => x.kind === 'private')
  const put = async (name, bytes) => {
    const path = `/api/workspaces/1/spaces/${space.id}/docs/${name}`
    const res = await context.request.fetch(path, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/octet-stream' },
      data: bytes,
    })
    assert.ok(res.ok(), `PUT ${path}: ${res.status()} ${await res.text()}`)
  }
  await put('plan.pptx', await slidesFile())
  await put('legacy.ppt', Buffer.from('not a deck'))
  await put('legacy.odp', Buffer.from('not a deck'))

  await page.goto('/w/1/knowledge')
  await page
    .getByRole('list', { name: 'Documents' })
    .getByRole('button', { name: /^plan\.pptx/ })
    .click()
  const frame = page.getByTitle('Preview of plan.pptx')
  await frame.waitFor()
  assert.equal(await frame.getAttribute('sandbox'), 'allow-same-origin')
  const inside = page.frameLocator('iframe[title="Preview of plan.pptx"]')
  await inside.getByText('Slide 1: Opening', { exact: true }).waitFor()
  await inside.getByText('Ship the outline', { exact: true }).waitFor()
  await inside.getByText('Slide 2: Close', { exact: true }).waitFor()
  await inside.getByText('Notes', { exact: true }).click()
  await inside.getByText('Say this aloud', { exact: true }).waitFor()
  await inside.getByRole('img', { name: 'plan.pptx' }).waitFor()
  assert.equal(await inside.locator('script').count(), 0)
  await page.getByRole('link', { name: 'Download' }).waitFor()

  for (const name of ['legacy.ppt', 'legacy.odp']) {
    await page
      .getByRole('list', { name: 'Documents' })
      .getByRole('button', { name: new RegExp(`^${name.replace('.', '\\.')}`) })
      .click()
    await page.getByRole('link', { name: 'Download' }).waitFor()
    assert.equal(await page.getByTitle(`Preview of ${name}`).count(), 0)
  }
  assert.deepEqual(
    messages.filter((m) => !m.includes('Blocked script execution in')),
    [],
  )
})

async function sheetFile() {
  const zip = new JSZip()
  const m = 'http://schemas.openxmlformats.org/spreadsheetml/2006/main'
  const o = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships'
  const p = 'http://schemas.openxmlformats.org/package/2006/relationships'
  const head = (inner) => `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>${inner}`
  zip.file(
    '[Content_Types].xml',
    head(
      `<Types xmlns="${p}"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/><Override PartName="/xl/worksheets/sheet2.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/><Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/><Override PartName="/xl/sharedStrings.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sharedStrings+xml"/></Types>`,
    ),
  )
  zip.file(
    '_rels/.rels',
    head(
      `<Relationships xmlns="${p}"><Relationship Id="rId1" Type="${o}/officeDocument" Target="xl/workbook.xml"/></Relationships>`,
    ),
  )
  zip.file(
    'xl/workbook.xml',
    head(
      `<workbook xmlns="${m}" xmlns:r="${o}"><sheets><sheet name="Sales" sheetId="1" r:id="rId1"/><sheet name="Costs" sheetId="2" r:id="rId2"/></sheets></workbook>`,
    ),
  )
  zip.file(
    'xl/_rels/workbook.xml.rels',
    head(
      `<Relationships xmlns="${p}"><Relationship Id="rId1" Type="${o}/worksheet" Target="worksheets/sheet1.xml"/><Relationship Id="rId2" Type="${o}/worksheet" Target="worksheets/sheet2.xml"/></Relationships>`,
    ),
  )
  zip.file('xl/sharedStrings.xml', head(`<sst xmlns="${m}"><si><t>Revenue</t></si></sst>`))
  zip.file(
    'xl/styles.xml',
    head(
      `<styleSheet xmlns="${m}"><numFmts count="1"><numFmt numFmtId="164" formatCode="0.0%"/></numFmts><fonts count="2"><font><sz val="11"/></font><font><b/><sz val="12"/><color rgb="FFFF0000"/></font></fonts><fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="solid"><fgColor rgb="FFFFF3E0"/></patternFill></fill></fills><borders count="2"><border><left/><right/><top/><bottom/></border><border><left style="thin"><color rgb="FF000000"/></left></border></borders><cellXfs count="3"><xf numFmtId="0"/><xf numFmtId="164"/><xf numFmtId="0" fontId="1" fillId="1" borderId="1" applyFont="1" applyFill="1" applyBorder="1" applyAlignment="1"><alignment horizontal="center"/></xf></cellXfs></styleSheet>`,
    ),
  )
  zip.file(
    'xl/worksheets/sheet1.xml',
    head(
      `<worksheet xmlns="${m}"><sheetData><row r="1" ht="24"><c r="A1" t="s" s="2"><v>0</v></c><c r="B1" s="1"><v>0.125</v></c></row><row r="2"><c r="A2"><f>B1*2</f><v>0.25</v></c></row></sheetData></worksheet>`,
    ),
  )
  zip.file(
    'xl/worksheets/sheet2.xml',
    head(`<worksheet xmlns="${m}"><sheetData><row r="1"><c r="A1"><v>42</v></c></row></sheetData></worksheet>`),
  )
  return zip.generateAsync({ type: 'nodebuffer' })
}

scenario('a spreadsheet opens with its sheets as tables and formatted values', async (s) => {
  const { page, context, messages } = s
  await setUp(s)
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const space = spaces.find((x) => x.kind === 'private')
  const put = async (name, bytes) => {
    const path = `/api/workspaces/1/spaces/${space.id}/docs/${name}`
    const res = await context.request.fetch(path, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/octet-stream' },
      data: bytes,
    })
    assert.ok(res.ok(), `PUT ${path}: ${res.status()} ${await res.text()}`)
  }
  await put('budget.xlsx', await sheetFile())
  await put('legacy.xls', Buffer.from('not a workbook'))

  await page.goto('/w/1/knowledge')
  await page
    .getByRole('list', { name: 'Documents' })
    .getByRole('button', { name: /^budget\.xlsx/ })
    .click()

  const frame = page.getByTitle('Preview of budget.xlsx')
  await frame.waitFor()
  assert.equal(await frame.getAttribute('sandbox'), 'allow-same-origin')
  const inside = page.frameLocator('iframe[title="Preview of budget.xlsx"]')
  await inside.getByText('Revenue').waitFor()
  await inside.getByText('12.5%').waitFor()
  await inside.getByText('0.25').waitFor()
  await inside.getByText('Values as last saved in Excel.').waitFor()
  assert.equal(await inside.locator('script').count(), 0)
  const revenue = inside.locator('td', { hasText: 'Revenue' })
  assert.equal(await revenue.evaluate((el) => getComputedStyle(el).fontWeight), '700')
  assert.equal(await revenue.evaluate((el) => getComputedStyle(el).color), 'rgb(255, 0, 0)')
  assert.equal(await revenue.evaluate((el) => getComputedStyle(el).backgroundColor), 'rgb(255, 243, 224)')
  assert.equal(await revenue.evaluate((el) => getComputedStyle(el).textAlign), 'center')
  assert.equal(await revenue.evaluate((el) => getComputedStyle(el).borderLeftColor), 'rgb(0, 0, 0)')
  assert.equal(
    await inside
      .locator('tbody tr')
      .first()
      .evaluate((el) => getComputedStyle(el).height),
    '32px',
  )
  await page.getByRole('link', { name: 'Download' }).waitFor()

  await page.getByRole('tablist', { name: 'Sheets' }).getByRole('tab', { name: 'Costs' }).click()
  await inside.getByText('42').waitFor()

  await page
    .getByRole('list', { name: 'Documents' })
    .getByRole('button', { name: /^legacy\.xls/ })
    .click()
  await page.getByRole('link', { name: 'Download' }).waitFor()
  assert.equal(await page.getByTitle('Preview of legacy.xls').count(), 0)
  assert.deepEqual(
    messages.filter((m) => !m.includes('Blocked script execution in')),
    [],
  )
})

scenario('a Word preview stays inside the page at phone widths and in both writing directions', async (s) => {
  const { page, context } = s
  await setUp(s)
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const space = spaces.find((x) => x.kind === 'private')
  const url = `/api/workspaces/1/spaces/${space.id}/docs/contract.docx`
  const res = await context.request.fetch(url, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/octet-stream' },
    data: await wordFile('Master agreement', 'Globex'),
  })
  assert.ok(res.ok(), `PUT ${url}: ${res.status()}`)
  await page.setViewportSize({ width: 390, height: 800 })
  await page.goto('/w/1/knowledge')
  await page
    .getByRole('list', { name: 'Documents' })
    .getByRole('button', { name: /^contract\.docx/ })
    .click()
  const inside = page.frameLocator('iframe[title="Preview of contract.docx"]')
  await inside.getByText('Master agreement').waitFor()
  for (const dir of ['ltr', 'rtl']) {
    await page.evaluate((value) => document.documentElement.setAttribute('dir', value), dir)
    for (const width of [320, 390]) {
      await page.setViewportSize({ width, height: 800 })
      const box = await page.getByTitle('Preview of contract.docx').boundingBox()
      assert.ok(box, `the frame has no box at ${width} (${dir})`)
      assert.ok(
        box.x >= 0 && box.x + box.width <= width + 0.5,
        `the frame leaves the page at ${width} (${dir}): ${JSON.stringify(box)}`,
      )
      await page
        .waitForFunction(() => document.documentElement.scrollWidth <= window.innerWidth, null, { timeout: 3_000 })
        .catch(() => {})
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
      assert.ok(overflow <= 0, `the page scrolls sideways by ${overflow}px at ${width} (${dir})`)
      const download = page.getByRole('link', { name: 'Download' })
      await download.scrollIntoViewIfNeeded()
      const link = await download.boundingBox()
      assert.ok(
        link && link.x >= 0 && link.x + link.width <= width + 0.5,
        `Download is out of reach at ${width} (${dir})`,
      )
    }
  }
})

scenario(
  'on a phone a document’s history keeps every version’s buttons inside its row and the screen, at 44px',
  async (s) => {
    const { page } = s
    await setUp(s)
    await page.goto('/w/1/knowledge')
    await page.getByRole('button', { name: 'New document', exact: true }).click()
    await page.getByLabel('Name', { exact: true }).fill('notes/plan.md')
    await page.getByRole('button', { name: 'Create', exact: true }).click()
    await page.getByLabel('Edit the document').getByLabel('Text').fill('# Plan\n\nFirst version of the plan.')
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    await page.getByText('First version of the plan.').waitFor()
    await page.getByRole('button', { name: 'Edit', exact: true }).click()
    await page.getByLabel('Edit the document').getByLabel('Text').fill('# Plan\n\nSecond version of the plan.')
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    await page.getByText('Second version of the plan.').waitFor()
    await page.getByRole('button', { name: 'History', exact: true }).click()
    await page.getByRole('list', { name: 'History' }).waitFor()

    await page.setViewportSize({ width: 390, height: 844 })
    await page.reload()
    await page.getByText('Second version of the plan.').waitFor()
    await page.getByRole('button', { name: 'History', exact: true }).click()
    const versions = page.getByRole('list', { name: 'History' }).getByRole('listitem')
    await versions.nth(1).getByRole('button', { name: 'Restore this version' }).waitFor()

    const width = 390
    for (const row of await versions.all()) {
      const rowBox = await row.boundingBox()
      assert.ok(rowBox.x >= 0 && rowBox.x + rowBox.width <= width + 0.5, `a version’s row is wider than the screen`)
      for (const button of await row.getByRole('button').all()) {
        const box = await button.boundingBox()
        const name = await button.textContent()
        assert.ok(
          box.x >= rowBox.x - 0.5 && box.x + box.width <= rowBox.x + rowBox.width + 0.5,
          `${name} runs past its row (${Math.round(box.x + box.width)} > ${Math.round(rowBox.x + rowBox.width)})`,
        )
      }
    }
    assert.deepEqual(await smallTargets(page, '[aria-label="History"] button'), [])
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
    assert.ok(overflow <= 0, `the page scrolls sideways by ${overflow}px`)
  },
  { touch: true },
)

scenario(
  'on a 320px phone the editor’s save-conflict notice keeps both of its buttons inside the screen',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((x) => x.kind === 'private')
    const doc = `/api/workspaces/1/spaces/${space.id}/docs/notes/plan.md`
    await api(context, 'PUT', doc, { content: '# Plan\n\nFirst version of the plan.' })

    await page.setViewportSize({ width: 320, height: 800 })
    await page.goto('/w/1/knowledge')
    const tree = page.getByRole('list', { name: 'Documents' })
    await tree.getByRole('button', { name: /^notes/ }).click()
    await tree.getByRole('button', { name: /^plan\.md/ }).click()
    await page.getByRole('button', { name: 'Edit', exact: true }).click()
    const editor = page.getByLabel('Edit the document')
    await editor.getByLabel('Text').fill('# Plan\n\nMy version of the plan.')

    const current = await api(context, 'GET', doc)
    await api(context, 'PUT', doc, { content: '# Plan\n\nTheir version.', base_version: current.version })
    await page.getByRole('button', { name: 'Save', exact: true }).click()

    const overwrite = page.getByRole('button', { name: 'Overwrite with mine' })
    await overwrite.waitFor()
    await page.evaluate(() => document.fonts.ready)
    const edges = await page.evaluate(() =>
      [...document.querySelectorAll('.ui-notice, .ui-notice button')].map((el) => {
        const r = el.getBoundingClientRect()
        return { name: el.textContent.trim().slice(0, 20), left: r.left, right: r.right, top: r.top, bottom: r.bottom }
      }),
    )
    assert.ok(edges.length >= 3, `the notice and its two buttons were expected: ${JSON.stringify(edges)}`)
    for (const edge of edges) {
      assert.ok(edge.left >= 0 && edge.right <= 320 + 0.5, `${edge.name} leaves the screen: ${JSON.stringify(edge)}`)
      assert.ok(
        edge.top >= 0 && edge.bottom <= 800 + 0.5,
        `${edge.name} is below or above the screen before any scrolling: ${JSON.stringify(edge)}`,
      )
    }
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
    assert.ok(overflow <= 0, `the page scrolls sideways by ${overflow}px`)
  },
  { touch: true },
)

async function createPlan(s) {
  const { page } = s
  await setUp(s)
  await page.goto('/w/1/knowledge')
  await page.getByText('Nothing in Files & Docs yet.').waitFor()
  await page.getByRole('button', { name: 'New document', exact: true }).click()
  await page.getByLabel('Name', { exact: true }).fill('notes/plan.md')
  await page.getByRole('button', { name: 'Create', exact: true }).click()
  await page.getByLabel('Edit the document').getByLabel('Text').fill('# Plan\n\nFirst version of the plan.')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await page.getByText('First version of the plan.').waitFor()
}

async function openPlanEditor(page) {
  const tree = page.getByRole('list', { name: 'Documents' })
  await tree.getByRole('button', { name: /^notes/ }).click()
  await tree.getByRole('button', { name: /^plan\.md/ }).click()
  await page.getByRole('button', { name: 'Edit', exact: true }).click()
  return page.getByLabel('Edit the document')
}

scenario(
  'on a phone the editor’s Save and Cancel stay inside the screen and the list keeps the page gutter',
  async (s) => {
    const { page } = s
    await createPlan(s)

    await page.setViewportSize({ width: 390, height: 664 })
    await page.goto('/w/1/knowledge')
    const gutter = 16
    const width = 390
    for (const control of [
      page.getByRole('heading', { name: 'Files & Docs', exact: true }),
      page.getByRole('button', { name: /^Create or upload in/ }),
      page.getByRole('searchbox').first(),
    ]) {
      const box = await control.boundingBox()
      assert.ok(box, 'a control of the document list has no box')
      assert.ok(box.x >= gutter - 0.5, `a control of the list starts ${box.x}px from the edge, not ${gutter}`)
      assert.ok(
        box.x + box.width <= width - gutter + 0.5,
        `a control of the list ends ${width - box.x - box.width}px from the edge, not ${gutter}`,
      )
    }
    const rowTops = []
    for (const control of [
      page.getByRole('heading', { name: 'Files & Docs', exact: true }),
      page.getByRole('button', { name: /^Create or upload in/ }),
      page.getByRole('button', { name: 'More actions for Files & Docs' }),
    ]) {
      const box = await control.boundingBox()
      rowTops.push(box.y + box.height / 2)
    }
    assert.ok(
      Math.max(...rowTops) - Math.min(...rowTops) <= 2,
      `the title and the actions are not on one row: ${rowTops}`,
    )
    for (const start of [
      page.getByRole('heading', { name: 'Files & Docs', exact: true }),
      page.getByRole('searchbox').first(),
    ]) {
      const box = await start.boundingBox()
      assert.ok(
        Math.abs(box.x - gutter) <= 0.5,
        `the list's heading or search starts ${box.x}px from the edge, not ${gutter}`,
      )
    }

    const editor = await openPlanEditor(page)
    await editor.getByLabel('Text').fill(Array.from({ length: 80 }, (_, i) => `line ${i}`).join('\n'))
    const height = page.viewportSize().height
    for (const name of ['Save', 'Cancel']) {
      const button = editor.getByRole('button', { name, exact: true })
      await button.waitFor()
      const box = await button.boundingBox()
      assert.ok(box, `${name} has no box`)
      assert.ok(
        box.y >= 0 && box.y + box.height <= height + 0.5,
        `${name} is out of the screen: ${Math.round(box.y + box.height)} of ${height}`,
      )
    }
  },
  { touch: true },
)

scenario(
  'on a phone a save conflict shows beside the pinned Save, inside the screen',
  async (s) => {
    const { page, context } = s
    await createPlan(s)

    await page.setViewportSize({ width: 390, height: 664 })
    await page.goto('/w/1/knowledge')
    const editor = await openPlanEditor(page)
    await editor.getByLabel('Text').fill(Array.from({ length: 80 }, (_, i) => `line ${i}`).join('\n'))

    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((x) => x.kind === 'private')
    const url = `/api/workspaces/1/spaces/${space.id}/docs/notes/plan.md`
    const { version } = await api(context, 'GET', url)
    await api(context, 'PUT', url, { content: '# Plan\n\nSomeone else’s version.', base_version: version })

    await editor.getByRole('button', { name: 'Save', exact: true }).click()
    const notice = editor.getByText('Someone changed this document since you started editing. Your text is still here.')
    await notice.waitFor()
    const height = page.viewportSize().height
    for (const target of [notice, editor.getByRole('button', { name: 'Overwrite with mine' })]) {
      const box = await target.boundingBox()
      assert.ok(box, 'the conflict notice has no box')
      assert.ok(
        box.y >= 0 && box.y + box.height <= height + 0.5,
        `the conflict notice is out of the screen: ${Math.round(box.y + box.height)} of ${height}`,
      )
    }
  },
  { touch: true },
)

scenario(
  'on a phone a failed save shows its error beside the pinned Save, inside the screen',
  async (s) => {
    const { page } = s
    await createPlan(s)

    await page.setViewportSize({ width: 390, height: 664 })
    await page.goto('/w/1/knowledge')
    const editor = await openPlanEditor(page)
    await editor.getByLabel('Text').fill(Array.from({ length: 80 }, (_, i) => `line ${i}`).join('\n'))
    await page.route('**/docs/notes/plan.md*', (route) =>
      route.request().method() === 'PUT'
        ? route.fulfill({
            status: 500,
            contentType: 'application/json',
            body: JSON.stringify({ error: 'internal', code: 'internal' }),
          })
        : route.fallback(),
    )

    await editor.getByRole('button', { name: 'Save', exact: true }).click()
    const alert = editor.getByRole('alert')
    await alert.waitFor()
    const box = await alert.boundingBox()
    assert.ok(box, 'the error notice has no box')
    const height = page.viewportSize().height
    assert.ok(
      box.y >= 0 && box.y + box.height <= height + 0.5,
      `the error notice is out of the screen: ${Math.round(box.y + box.height)} of ${height}`,
    )
  },
  { touch: true },
)

scenario('on a desktop the editor’s action row has no padding of its own', async (s) => {
  const { page } = s
  await createPlan(s)

  await page.getByRole('button', { name: 'Edit', exact: true }).click()
  const editor = page.getByLabel('Edit the document')
  await editor.getByLabel('Text').waitFor()
  const save = await editor.getByRole('button', { name: 'Save', exact: true }).boundingBox()
  const row = await editor.locator('.kb-editor-foot').boundingBox()
  assert.ok(save && row, 'the action row has no box')
  assert.ok(
    Math.abs(row.height - save.height) <= 0.5,
    `the action row is ${row.height}px tall around a ${save.height}px button`,
  )
})

scenario('Files & Docs header’s New menu opens each form by keyboard, and its title is never clipped', async (s) => {
  const { page } = s
  await setUp(s)
  await page.goto('/w/1/knowledge')
  await page.getByText('Nothing in Files & Docs yet.').waitFor()
  const menu = page.getByRole('button', { name: /^Create or upload in/ })
  for (const [steps, dialog] of [
    [0, 'New document'],
    [1, 'New folder'],
    [2, 'New whiteboard'],
    [3, 'Upload a file'],
  ]) {
    await menu.focus()
    await page.keyboard.press('Enter')
    for (let i = 0; i < steps; i++) await page.keyboard.press('ArrowDown')
    await page.keyboard.press('Enter')
    await page.getByRole('dialog', { name: dialog }).waitFor()
    await page.keyboard.press('Escape')
    await page.getByRole('dialog').waitFor({ state: 'detached' })
  }
  for (const width of [1000, 820, 390, 320]) {
    await page.setViewportSize({ width, height: 800 })
    const title = page.getByRole('heading', { name: 'Files & Docs', exact: true })
    const clipped = await title.evaluate((el) => el.scrollWidth > el.clientWidth)
    assert.equal(clipped, false, `the title is clipped at ${width}px`)
  }
})
