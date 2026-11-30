// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import JSZip from 'jszip'
import { expect, test } from 'vitest'
import { t } from '../../i18n'
import { ArchiveTooLarge } from './archive'
import { type Bullet, type DeckLabels, DeckUnreadable, readDeck, renderDeck } from './pptx'

const P = 'http://schemas.openxmlformats.org/presentationml/2006/main'
const A = 'http://schemas.openxmlformats.org/drawingml/2006/main'
const R = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships'
const PKG = 'http://schemas.openxmlformats.org/package/2006/relationships'
const MC = 'http://schemas.openxmlformats.org/markup-compatibility/2006'
const SLIDE = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide'
const NOTES = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships/notesSlide'

const PNG = Uint8Array.from(
  atob('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=='),
  (char) => char.charCodeAt(0),
)

function esc(value: string): string {
  return value.replace(/[&<>]/g, (char) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;' })[char] ?? char)
}

interface SlideSpec {
  title: string
  kind?: 'title' | 'ctrTitle'
  bullets?: Bullet[]
  notes?: string
  extra?: string
}

function slideXml(slide: SlideSpec): string {
  const bullets = (slide.bullets ?? [])
    .map((bullet) => `<dml:p><dml:pPr lvl="${bullet.level}"/><dml:r><dml:t>${esc(bullet.text)}</dml:t></dml:r></dml:p>`)
    .join('')
  return `<?xml version="1.0" encoding="UTF-8"?>
<pxx:sld xmlns:pxx="${P}" xmlns:dml="${A}" xmlns:mc="${MC}">
  <pxx:cSld><pxx:spTree>
    <pxx:sp>
      <pxx:nvSpPr><pxx:cNvPr id="1" name="Title"/><pxx:nvPr><pxx:ph type="${slide.kind ?? 'title'}"/></pxx:nvPr></pxx:nvSpPr>
      <pxx:txBody><dml:p><dml:r><dml:t>${esc(slide.title)}</dml:t></dml:r></dml:p></pxx:txBody>
    </pxx:sp>
    <pxx:sp>
      <pxx:nvSpPr><pxx:cNvPr id="2" name="Body"/><pxx:nvPr><pxx:ph type="body"/></pxx:nvPr></pxx:nvSpPr>
      <pxx:txBody>${bullets}${slide.extra ?? ''}</pxx:txBody>
    </pxx:sp>
  </pxx:spTree></pxx:cSld>
</pxx:sld>`
}

function notesXml(notes: string): string {
  return `<?xml version="1.0" encoding="UTF-8"?>
<pxx:notes xmlns:pxx="${P}" xmlns:dml="${A}">
  <pxx:cSld><pxx:spTree>
    <pxx:sp>
      <pxx:nvSpPr><pxx:nvPr><pxx:ph type="sldImg"/></pxx:nvPr></pxx:nvSpPr>
      <pxx:txBody><dml:p><dml:r><dml:t>Picture of the slide</dml:t></dml:r></dml:p></pxx:txBody>
    </pxx:sp>
    <pxx:sp>
      <pxx:nvSpPr><pxx:nvPr><pxx:ph type="body"/></pxx:nvPr></pxx:nvSpPr>
      <pxx:txBody><dml:p><dml:r><dml:t>${esc(notes)}</dml:t></dml:r></dml:p></pxx:txBody>
    </pxx:sp>
    <pxx:sp>
      <pxx:nvSpPr><pxx:nvPr><pxx:ph type="sldNum"/></pxx:nvPr></pxx:nvSpPr>
      <pxx:txBody><dml:p><dml:fld><dml:t>1</dml:t></dml:fld></dml:p></pxx:txBody>
    </pxx:sp>
  </pxx:spTree></pxx:cSld>
</pxx:notes>`
}

async function deckBytes(slides: SlideSpec[], thumbnail: Uint8Array | null = PNG): Promise<ArrayBuffer> {
  const zip = new JSZip()
  if (thumbnail) zip.file('docProps/thumbnail.png', thumbnail)
  const listed: string[] = []
  const rels: string[] = []
  slides.forEach((slide, index) => {
    const part = `slides/slide${slides.length - index}.xml`
    const id = `rId${index + 2}`
    listed.push(`<pxx:sldId id="${256 + index}" rel:id="${id}"/>`)
    rels.push(`<Relationship Id="${id}" Type="${SLIDE}" Target="${part}"/>`)
    zip.file(`ppt/${part}`, slideXml(slide))
    if (slide.notes !== undefined) {
      const name = `slide${slides.length - index}.xml`
      zip.file(
        `ppt/slides/_rels/${name}.rels`,
        `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="${PKG}"><Relationship Id="n1" Type="${NOTES}" Target="../notesSlides/notes${slides.length - index}.xml"/></Relationships>`,
      )
      zip.file(`ppt/notesSlides/notes${slides.length - index}.xml`, notesXml(slide.notes))
    }
  })
  zip.file(
    'ppt/presentation.xml',
    `<?xml version="1.0" encoding="UTF-8"?><pxx:presentation xmlns:pxx="${P}" xmlns:rel="${R}"><pxx:sldIdLst>${listed.join('')}</pxx:sldIdLst></pxx:presentation>`,
  )
  zip.file(
    'ppt/_rels/presentation.xml.rels',
    `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="${PKG}">${[...rels].reverse().join('')}</Relationships>`,
  )
  return zip.generateAsync({ type: 'arraybuffer' })
}

function labels(): DeckLabels {
  return {
    slide: (n, title) => t('knowledge.preview.slide', { n, title }),
    untitled: t('knowledge.preview.untitled'),
    notes: t('knowledge.preview.notes'),
    cover: t('knowledge.preview.cover'),
    outline: t('knowledge.preview.outlineNote'),
    cut: t('knowledge.preview.cut'),
  }
}

const fallback = `<mc:AlternateContent><mc:Choice Requires="x"><dml:p><dml:r><dml:t>Kept</dml:t></dml:r></dml:p></mc:Choice><mc:Fallback><dml:p><dml:r><dml:t>Dropped</dml:t></dml:r></dml:p></mc:Fallback></mc:AlternateContent>`

test('slide order follows the presentation, with titles, bullet levels and notes', async () => {
  const deck = await readDeck(
    await deckBytes([
      {
        title: 'From the later part',
        bullets: [
          { level: 0, text: 'Parent' },
          { level: 1, text: 'Child' },
        ],
        notes: 'Say this',
        extra: fallback,
      },
      { title: 'From the earlier part', kind: 'ctrTitle' },
    ]),
  )
  expect(deck.slides.map((slide) => slide.title)).toEqual(['From the later part', 'From the earlier part'])
  expect(deck.slides[0].bullets).toEqual([
    { level: 0, text: 'Parent' },
    { level: 1, text: 'Child' },
    { level: 0, text: 'Kept' },
  ])
  expect(deck.slides[0].notes).toBe('Say this')
  expect(deck.slides[0].notes).not.toContain('Picture')
  expect(deck.cover).not.toBeNull()
  expect(deck.cover?.type).toBe('image/png')
  expect(deck.cut).toBe(false)

  const root = document.createElement('div')
  const urls: string[] = []
  renderDeck(deck, root, 'plan.pptx', labels(), (url) => urls.push(url))
  const items = [...root.querySelectorAll('ol > li')]
  expect(items.map((item) => item.querySelector('p')?.textContent)).toEqual([
    'Slide 1: From the later part',
    'Slide 2: From the earlier part',
  ])
  expect(items[0].querySelector('ul > li')?.textContent).toContain('Parent')
  expect(items[0].querySelector('ul > li > ul > li')?.textContent).toBe('Child')
  expect(items[0].querySelector('summary')?.textContent).toBe('Notes')
  expect(items[0].querySelector('details')?.textContent).toContain('Say this')
  expect(root.querySelector('img')?.getAttribute('alt')).toBe('plan.pptx')
  expect(root.querySelector('figcaption')?.textContent).toBe('Cover')
  expect(root.textContent).toContain('Text of each slide; download the file to see the design')
  expect(root.querySelector('script')).toBeNull()
  expect(urls).toHaveLength(1)
  for (const url of urls) URL.revokeObjectURL(url)
})

test('a deck without a thumbnail still has its outline', async () => {
  const deck = await readDeck(await deckBytes([{ title: '' }], null))
  expect(deck.cover).toBeNull()
  expect(deck.slides).toEqual([{ title: '', bullets: [], notes: '', cut: false }])
  const root = document.createElement('div')
  renderDeck(deck, root, 'empty.pptx', labels(), () => {})
  expect(root.querySelector('img')).toBeNull()
  expect(root.textContent).toContain('Slide 1: Untitled')
})

test('malformed parts are a clean error', async () => {
  const zip = new JSZip()
  zip.file(
    'ppt/presentation.xml',
    `<?xml version="1.0" encoding="UTF-8"?><pxx:presentation xmlns:pxx="${P}" xmlns:rel="${R}"><pxx:sldIdLst><pxx:sldId id="1" rel:id="rId2"/></pxx:sldIdLst></pxx:presentation>`,
  )
  zip.file(
    'ppt/_rels/presentation.xml.rels',
    `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="${PKG}"><Relationship Id="rId2" Type="${SLIDE}" Target="slides/slide1.xml"/></Relationships>`,
  )
  zip.file('ppt/slides/slide1.xml', '<pxx:sld><not closed')
  await expect(readDeck(await zip.generateAsync({ type: 'arraybuffer' }))).rejects.toBeInstanceOf(DeckUnreadable)
  await expect(readDeck(new TextEncoder().encode('not a deck').buffer)).rejects.toBeInstanceOf(DeckUnreadable)
  await expect(readDeck(new ArrayBuffer(0))).rejects.toBeInstanceOf(DeckUnreadable)
})

test('limits cut the outline and leave a note', async () => {
  const many = Array.from({ length: 301 }, (_, index) => ({ title: `Slide title ${index + 1}` }))
  const counted = await readDeck(await deckBytes(many, null))
  expect(counted.slides).toHaveLength(300)
  expect(counted.slides[0].title).toBe('Slide title 1')
  expect(counted.slides[299].title).toBe('Slide title 300')
  expect(counted.cut).toBe(true)

  const long = await readDeck(await deckBytes([{ title: 'a'.repeat(20_001) }], null))
  expect(long.slides[0].title).toHaveLength(20_000)
  expect(long.slides[0].cut).toBe(true)
  expect(long.cut).toBe(true)
  const root = document.createElement('div')
  renderDeck(long, root, 'long.pptx', labels(), () => {})
  expect(root.textContent).toContain('The rest of this deck is left out.')
  expect(root.textContent).not.toContain('a'.repeat(20_001))
})

test('an archive that expands past the budget is refused', async () => {
  const zip = new JSZip()
  zip.file('ppt/media/zeros.bin', new Uint8Array(50_000))
  zip.file('ppt/presentation.xml', '<pxx:presentation/>')
  const bytes = await zip.generateAsync({ type: 'arraybuffer', compression: 'DEFLATE' })
  await expect(readDeck(bytes, { expandedBytes: 1_000, parts: 100 })).rejects.toBeInstanceOf(ArchiveTooLarge)
})

test('slide text is inserted as text, never as HTML', async () => {
  const deck = await readDeck(
    await deckBytes(
      [{ title: '<script>alert(1)</script>', bullets: [{ level: 0, text: '<img src=x onerror=alert(1)>' }] }],
      null,
    ),
  )
  const root = document.createElement('div')
  renderDeck(deck, root, 'plan.pptx', labels(), () => {})
  expect(root.querySelector('script')).toBeNull()
  expect(root.querySelector('img')).toBeNull()
  expect(root.textContent).toContain('<script>alert(1)</script>')
  expect(root.textContent).toContain('<img src=x onerror=alert(1)>')
})

test('the outline is built without innerHTML', () => {
  const text = readFileSync(join(__dirname, 'pptx.ts'), 'utf8')
  expect(text).not.toMatch(/innerHTML|insertAdjacentHTML|outerHTML|document\.write/)
})
