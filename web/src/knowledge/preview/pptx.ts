import { ARCHIVE_LIMITS, type ArchiveLimits, ArchiveTooLarge, openArchive } from './archive'

const PRESENTATION = 'http://schemas.openxmlformats.org/presentationml/2006/main'
const DRAWING = 'http://schemas.openxmlformats.org/drawingml/2006/main'
const PACKAGE_RELS = 'http://schemas.openxmlformats.org/package/2006/relationships'
const OFFICE_RELS = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships'
const MARKUP_COMPAT = 'http://schemas.openxmlformats.org/markup-compatibility/2006'
const SLIDE_REL = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide'
const NOTES_REL = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships/notesSlide'

export const MAX_SLIDES = 300
export const MAX_SLIDE_CHARS = 20_000

const THUMBNAILS = ['docProps/thumbnail.jpeg', 'docProps/thumbnail.jpg', 'docProps/thumbnail.png']

export class DeckUnreadable extends Error {
  constructor() {
    super('the presentation could not be read')
    this.name = 'DeckUnreadable'
  }
}

export interface Bullet {
  level: number
  text: string
}

export interface SlideText {
  title: string
  bullets: Bullet[]
  notes: string
  cut: boolean
}

export interface Deck {
  cover: Blob | null
  slides: SlideText[]
  cut: boolean
}

export interface DeckLabels {
  slide: (n: number, title: string) => string
  untitled: string
  notes: string
  cover: string
  outline: string
  cut: string
}

type Archive = Awaited<ReturnType<typeof openArchive>>

function xml(text: string): XMLDocument {
  const doc = new DOMParser().parseFromString(text, 'application/xml')
  if (doc.getElementsByTagName('parsererror').length > 0) throw new DeckUnreadable()
  return doc
}

function resolve(base: string, target: string): string | null {
  let decoded: string
  try {
    decoded = decodeURIComponent(target)
  } catch {
    return null
  }
  if (decoded.includes('\\') || decoded.includes(':')) return null
  const absolute = decoded.startsWith('/')
  const stack = absolute ? [] : base.split('/').slice(0, -1)
  for (const part of decoded.split('/')) {
    if (part === '' || part === '.') continue
    if (part === '..') {
      if (stack.length === 0) return null
      stack.pop()
      continue
    }
    stack.push(part)
  }
  return stack.length > 0 ? stack.join('/') : null
}

interface Rel {
  id: string
  type: string
  target: string
}

function relationships(doc: XMLDocument, base: string): Rel[] {
  const out: Rel[] = []
  for (const el of doc.getElementsByTagNameNS(PACKAGE_RELS, 'Relationship')) {
    if (el.getAttribute('TargetMode') === 'External') continue
    const id = el.getAttribute('Id')
    const type = el.getAttribute('Type')
    const target = el.getAttribute('Target')
    if (!id || !type || !target) continue
    const path = resolve(base, target)
    if (!path) continue
    out.push({ id, type, target: path })
  }
  return out
}

function relsPath(part: string): string {
  const slash = part.lastIndexOf('/')
  const dir = slash === -1 ? '' : part.slice(0, slash + 1)
  const name = part.slice(slash + 1)
  return `${dir}_rels/${name}.rels`
}

function officeId(el: Element): string | null {
  for (const attr of el.attributes) {
    if (attr.namespaceURI === OFFICE_RELS && attr.localName === 'id') return attr.value
  }
  return null
}

function inside(el: Element, ns: string, name: string): boolean {
  let node: Element | null = el
  while (node) {
    if (node.namespaceURI === ns && node.localName === name) return true
    node = node.parentElement
  }
  return false
}

function shapeOf(el: Element): Element | null {
  let node: Element | null = el
  while (node) {
    if (node.namespaceURI === PRESENTATION && node.localName === 'sp') return node
    node = node.parentElement
  }
  return null
}

function placeholder(shape: Element, types: readonly string[]): boolean {
  for (const ph of shape.getElementsByTagNameNS(PRESENTATION, 'ph')) {
    if (shapeOf(ph) !== shape) continue
    const type = ph.getAttribute('type')
    if (type !== null && types.includes(type)) return true
  }
  return false
}

function paragraphText(p: Element): string {
  let out = ''
  const walk = (node: Node) => {
    if (node.nodeType === Node.TEXT_NODE) {
      const parent = node.parentElement
      if (parent?.namespaceURI === DRAWING && parent.localName === 't') out += node.nodeValue ?? ''
      return
    }
    if (node.nodeType !== Node.ELEMENT_NODE) return
    const el = node as Element
    if (el.namespaceURI === DRAWING && el.localName === 'br') out += '\n'
    else if (el.namespaceURI === DRAWING && el.localName === 'tab') out += '\t'
    else for (const child of el.childNodes) walk(child)
  }
  for (const child of p.childNodes) walk(child)
  return out.trim()
}

function levelOf(p: Element): number {
  for (const child of p.children) {
    if (child.namespaceURI !== DRAWING || child.localName !== 'pPr') continue
    const raw = child.getAttribute('lvl')
    if (raw === null) return 0
    const level = Number(raw)
    if (!Number.isInteger(level) || level < 0) return 0
    return Math.min(level, 8)
  }
  return 0
}

interface Paragraph {
  title: boolean
  notesBody: boolean
  level: number
  text: string
}

function paragraphs(root: Document | Element): Paragraph[] {
  const out: Paragraph[] = []
  for (const p of root.getElementsByTagNameNS(DRAWING, 'p')) {
    if (inside(p, MARKUP_COMPAT, 'Fallback')) continue
    const text = paragraphText(p)
    if (!text) continue
    const shape = shapeOf(p)
    out.push({
      title: shape !== null && placeholder(shape, ['title', 'ctrTitle']),
      notesBody: shape !== null && placeholder(shape, ['body']),
      level: levelOf(p),
      text,
    })
  }
  return out
}

function clip(value: string, used: { n: number }, cut: { v: boolean }): string {
  const room = MAX_SLIDE_CHARS - used.n
  if (room <= 0) {
    cut.v = true
    return ''
  }
  if (value.length > room) {
    cut.v = true
    used.n = MAX_SLIDE_CHARS
    return value.slice(0, room)
  }
  used.n += value.length
  return value
}

function slideText(parts: Paragraph[], notes: string): SlideText {
  const used = { n: 0 }
  const cut = { v: false }
  const titles: string[] = []
  const bullets: Bullet[] = []
  for (const part of parts) {
    const text = clip(part.text, used, cut)
    if (!text) continue
    if (part.title) titles.push(text)
    else bullets.push({ level: part.level, text })
  }
  const note = clip(notes, used, cut)
  return { title: titles.join(' '), bullets, notes: note, cut: cut.v }
}

async function textPart(zip: Archive, path: string): Promise<string> {
  const file = zip.file(path)
  if (!file || file.dir) throw new DeckUnreadable()
  return file.async('string')
}

async function notesOf(zip: Archive, slidePath: string): Promise<string> {
  const rels = zip.file(relsPath(slidePath))
  if (!rels || rels.dir) return ''
  const link = relationships(xml(await rels.async('string')), slidePath).find((rel) => rel.type === NOTES_REL)
  if (!link) return ''
  const notes = paragraphs(xml(await textPart(zip, link.target)))
  return notes
    .filter((part) => part.notesBody)
    .map((part) => part.text)
    .join('\n')
}

async function coverOf(zip: Archive): Promise<Blob | null> {
  for (const path of THUMBNAILS) {
    const file = zip.file(path)
    if (!file || file.dir) continue
    const data = await file.async('uint8array')
    const type = path.endsWith('.png') ? 'image/png' : 'image/jpeg'
    return new Blob([new Uint8Array(data)], { type })
  }
  return null
}

export async function readDeck(bytes: ArrayBuffer, limits: ArchiveLimits = ARCHIVE_LIMITS): Promise<Deck> {
  let zip: Archive
  try {
    zip = await openArchive(bytes, limits)
  } catch (error) {
    if (error instanceof ArchiveTooLarge) throw error
    throw new DeckUnreadable()
  }
  let presentation: XMLDocument
  let rels: XMLDocument
  try {
    presentation = xml(await textPart(zip, 'ppt/presentation.xml'))
    rels = xml(await textPart(zip, 'ppt/_rels/presentation.xml.rels'))
  } catch (error) {
    if (error instanceof DeckUnreadable) throw error
    throw new DeckUnreadable()
  }
  if (
    presentation.documentElement.namespaceURI !== PRESENTATION ||
    presentation.documentElement.localName !== 'presentation'
  ) {
    throw new DeckUnreadable()
  }
  const byId = new Map(relationships(rels, 'ppt/presentation.xml').map((rel) => [rel.id, rel]))
  const paths: string[] = []
  let cut = false
  for (const sld of presentation.getElementsByTagNameNS(PRESENTATION, 'sldId')) {
    const id = officeId(sld)
    const rel = id === null ? undefined : byId.get(id)
    if (!rel || rel.type !== SLIDE_REL) throw new DeckUnreadable()
    if (paths.length >= MAX_SLIDES) {
      cut = true
      break
    }
    paths.push(rel.target)
  }
  const slides: SlideText[] = []
  for (const path of paths) {
    let body: XMLDocument
    let notes: string
    try {
      body = xml(await textPart(zip, path))
      notes = await notesOf(zip, path)
    } catch (error) {
      if (error instanceof DeckUnreadable) throw error
      throw new DeckUnreadable()
    }
    const slide = slideText(paragraphs(body), notes)
    if (slide.cut) cut = true
    slides.push(slide)
  }
  return { cover: await coverOf(zip), slides, cut }
}

function element(doc: Document, tag: string, text?: string): HTMLElement {
  const node = doc.createElement(tag)
  if (text !== undefined) node.textContent = text
  return node
}

function addBullets(parent: HTMLElement, bullets: Bullet[]) {
  const doc = parent.ownerDocument
  const lists: HTMLUListElement[] = []
  for (const bullet of bullets) {
    while (lists.length > bullet.level + 1) lists.pop()
    while (lists.length < bullet.level + 1) {
      const ul = doc.createElement('ul')
      const current = lists.at(-1)
      const host = current?.lastElementChild ?? current ?? parent
      host.append(ul)
      lists.push(ul)
    }
    lists[bullet.level].append(element(doc, 'li', bullet.text))
  }
}

export function renderDeck(
  deck: Deck,
  into: HTMLElement,
  name: string,
  labels: DeckLabels,
  track: (url: string) => void,
) {
  const doc = into.ownerDocument
  const style = element(doc, 'style')
  style.textContent = [
    'body{margin:0;padding:1rem;font:16px/1.5 system-ui,sans-serif}',
    'img{max-inline-size:100%;block-size:auto}',
    'figure{margin:0 0 1rem}',
    'ol,ul{padding-inline-start:1.25rem}',
    'p{white-space:pre-wrap}',
  ].join('')
  into.append(style)
  into.append(element(doc, 'p', labels.outline))
  if (deck.cover) {
    const url = URL.createObjectURL(deck.cover)
    track(url)
    const figure = element(doc, 'figure')
    const img = doc.createElement('img')
    img.src = url
    img.alt = name
    figure.append(img, element(doc, 'figcaption', labels.cover))
    into.append(figure)
  }
  const list = doc.createElement('ol')
  deck.slides.forEach((slide, index) => {
    const item = element(doc, 'li')
    item.append(element(doc, 'p', labels.slide(index + 1, slide.title || labels.untitled)))
    if (slide.bullets.length > 0) addBullets(item, slide.bullets)
    if (slide.notes) {
      const details = element(doc, 'details')
      details.append(element(doc, 'summary', labels.notes), element(doc, 'p', slide.notes))
      item.append(details)
    }
    list.append(item)
  })
  into.append(list)
  if (deck.cut) into.append(element(doc, 'p', labels.cut))
}
