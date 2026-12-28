import { safePicture } from '../svg/inertSvg'
import { marksIn } from '../svg/marks'
import { type Budget, COST, freeBudget, NoPage, pageBudget } from './budget'
import { type CssCleaner, cleanValue, cssCleaner, inGroup, readStyles, readsTheSame } from './cleanCss'
import type { ReadCss } from './cssItems'
import { type Kind, type PageShape, TEXT_ATTRIBUTE } from './cssSelector'
import { drawnField, FIELDS } from './fields'
import { grownSize } from './growth'
import { isSeen, scrollersIn, scrolls } from './visible'

export const PAGE_LIMITS = {
  maxBytes: 200_000,
  maxGrown: 1_000_000,
  maxMarks: 12_000,
  maxDepth: 64,
  maxAttributes: 256,
  maxCss: 100_000,
  maxCssItems: 6000,
  maxPictures: 6,
  maxTabStops: 20,
}
export const PAGE_POLICY =
  "default-src 'none'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'"

const SVG = 'http://www.w3.org/2000/svg'
const MATH = 'http://www.w3.org/1998/Math/MathML'
const MAX_TITLE = 60
const MAX_WORDS = 500
const SHORT = 8
const BASE = [
  ':where(body){font-family:system-ui,sans-serif;overflow-wrap:break-word}',
  ':where(x-form,x-dialog){display:block}',
  ':where(x-input,x-select,x-textarea){display:inline-block;box-sizing:border-box;min-width:9em;padding:2px 6px;border:1px solid gray;border-radius:3px;background:white;color:black;font-size:.85em}',
  ':where(x-textarea){min-height:3.5em;white-space:pre-wrap}',
  ':where([data-hint]){opacity:.6}',
  ':where(x-input[type=checkbox],x-input[type=radio]){width:1em;height:1em;min-width:1em;min-height:1em;margin:3px 4px;font-size:13px;line-height:1;text-align:center;vertical-align:middle}',
  'x-input[type=checkbox],x-input[type=radio]{padding:0!important}',
  ':where(x-input[type=radio]){border-radius:50%}',
  ':where(x-input[type=checkbox][data-checked])::before{content:"\\2713"}',
  ':where(x-input[type=radio][data-checked]){background:radial-gradient(black 40%,white 50%)}',
  ':where(x-select)::after{content:" \\25be"}',
].join('')
const STILL =
  '@media (prefers-reduced-motion:reduce){*,::before,::after{animation-duration:.01ms!important;animation-delay:0s!important;animation-iteration-count:1!important;transition:none!important}}'

const words = (text: string) => text.trim().split(/\s+/)
const ELEMENTS = new Set(
  words(`article section header footer main nav aside address div span p h1 h2 h3 h4 h5 h6 hgroup strong b i em s u
  small big strike tt font acronym nobr dir output picture search map code kbd samp var pre blockquote q cite dfn abbr time data hr br wbr ol ul li dl dt dd menu table caption
  colgroup col thead tbody tfoot tr th td figure figcaption mark sup sub del ins bdi bdo ruby rt rp a img button label
  fieldset legend details summary progress meter center`),
)
const VOID = new Set(['hr', 'br', 'wbr', 'col', 'img'])
const SILENT = new Set(
  words(
    'style title template datalist noembed noframes link meta base source track param area desc metadata annotation annotation-xml',
  ),
)
const LEFT_OUT = new Set(words('script iframe frame frameset object embed video audio canvas portal applet'))
const REWRITTEN = new Map([
  ['form', 'x-form'],
  ['dialog', 'x-dialog'],
  ['xmp', 'pre'],
  ['listing', 'pre'],
  ['plaintext', 'pre'],
])
const FORMULAS = new Set(
  words(`math mrow mi mn mo ms mtext mspace msup msub msubsup mfrac msqrt mroot munder mover munderover mmultiscripts
  mprescripts none mtable mtr mtd mpadded mphantom mstyle merror semantics`),
)
const SHAPES = new Set(
  words('svg g defs path rect circle ellipse line polyline polygon text tspan linearGradient radialGradient stop'),
)
const GROUPS = new Set(['svg', 'g', 'defs', 'text', 'tspan', 'linearGradient', 'radialGradient', 'stop'])
const RUNS = 'script:not([type*=json]),link[rel~=stylesheet]:not([href*=font])'

const NUMBER = /^-?\d{1,5}(?:\.\d{1,6})?(?:%|px)?$/
const MEASURE = /^\s*[+-]?(?:\d{1,12}(?:\.\d{0,12})?|\.\d{1,12})(?:e[+-]?\d{1,2})?\s*$/i
const MEASURES = /^(?:start|value|min|max|low|high|optimum)$/
const MEASURED = new Set(['ol', 'li', 'meter', 'progress'])
const MAX_SPAN = 99
const LENGTH = /^(?:[+-]?(?:\d{1,4}(?:\.\d{1,4})?|\.\d{1,4})(?:px|em|ex|rem|pt|%)?|thin|medium|thick)$/i
const WORD = /^[\w ./:+-]{1,60}$/
const COLOR = /^#?[\da-z]{1,30}$/i
const NUMBERS = /^[\d\s.,+-]*$/
const PATH = /^[\d\s.,+\-mzlhvcsqta]*$/i
const LONG_NUMBER = /(?<![\d.])\d{6}/
const PAINT = /^url\(#[\w-]+\)$/

const byName = (names: string, value: RegExp) => words(names).map((name) => [name, value] as const)
const ATTRIBUTES = new Map<string, RegExp>([
  ...byName('width height border cellpadding cellspacing', NUMBER),
  ...byName('align valign scope datetime type', WORD),
  ...byName('hidden open reversed nowrap', /^/),
  ...byName('bgcolor color text', COLOR),
  ['size', /^[+-]?\d{1,2}$/],
  ['face', /^[\w ,'"-]{1,200}$/],
  ['dir', /^(?:ltr|rtl|auto)$/i],
])
const FORMULA_ATTRIBUTES = new Map<string, RegExp>([
  ...byName(
    'displaystyle stretchy fence separator accent accentunder symmetric largeop movablelimits form',
    /^(?:true|false|prefix|infix|postfix)$/i,
  ),
  ...byName('width height depth lspace rspace voffset minsize maxsize mathsize scriptlevel linethickness', LENGTH),
  ...byName('mathcolor mathbackground', COLOR),
  ...byName('mathvariant columnalign rowalign', WORD),
  ['display', /^(?:block|inline)$/i],
])
const SHAPE_ATTRIBUTES = new Map<string, RegExp>([
  ...byName('viewBox points', NUMBERS),
  ...byName('preserveAspectRatio gradientUnits spreadMethod', WORD),
  ['d', PATH],
])
const SHAPE_VALUES = new Set(
  words(`x y x1 y1 x2 y2 cx cy r rx ry fx fy dx dy width height offset transform gradientTransform fill stroke
  fill-opacity fill-rule stroke-width stroke-opacity stroke-linecap stroke-linejoin stroke-dashoffset opacity color
  stop-color stop-opacity font-size font-weight font-family font-style text-anchor dominant-baseline letter-spacing
  visibility display`),
)

export interface BuiltPage {
  markup: string
  title: string | null
  short: boolean
  leftOut: boolean
}

function escaped(text: string): string {
  return text.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;')
}

function spanOf(name: string, value: string): string | null {
  const span = Number(/^\s*\+?(\d+)/.exec(value)?.[1] ?? Number.NaN)
  if (Number.isNaN(span)) return null
  if (span > MAX_SPAN && name === 'rowspan') throw new NoPage()
  return String(Math.min(span, MAX_SPAN))
}

function measureOf(value: string): string | null {
  if (MEASURE.test(value)) return value
  if (/\d/.test(value)) throw new NoPage()
  return null
}

function attributeValue(element: Element, name: string, value: string): string | null {
  if (TEXT_ATTRIBUTE.test(name)) return value.length <= MAX_WORDS ? value : null
  if (element.namespaceURI === SVG) {
    if (SHAPE_VALUES.has(name)) return /^(?:fill|stroke)$/.test(name) && PAINT.test(value) ? value : cleanValue(value)
    return SHAPE_ATTRIBUTES.get(name)?.test(value) && !LONG_NUMBER.test(value) ? value : null
  }
  if (/^(?:col|row|column)?span$/.test(name)) return spanOf(name, value)
  if (element.namespaceURI === MATH) return FORMULA_ATTRIBUTES.get(name)?.test(value) ? value : null
  if (MEASURES.test(name)) return MEASURED.has(element.localName) ? measureOf(value) : null
  return ATTRIBUTES.get(name)?.test(value) ? value : null
}

function isPicture(address: string): boolean {
  try {
    return /^data:/i.test(address) && safePicture(address)
  } catch {
    return false
  }
}

function titleOf(doc: Document): string | null {
  const letters = Array.from(doc.title.replace(/[\p{C}\s]+/gu, ' ').trim())
  if (letters.length === 0) return null
  return letters.length > MAX_TITLE ? `${letters.slice(0, MAX_TITLE - 1).join('')}…` : letters.join('')
}

function drawnTag(element: Element): string {
  const tag = element.localName
  if (element.namespaceURI === SVG || element.namespaceURI === MATH) return tag
  if (FIELDS.has(tag)) return `x-${tag}`
  return REWRITTEN.get(tag) ?? (ELEMENTS.has(tag) || /^(?:html|body)$/.test(tag) ? tag : 'span')
}

function sizesOf(all: readonly Element[]): Map<Element, number> {
  const sizes = new Map<Element, number>()
  for (const element of all.toReversed()) {
    const size = (sizes.get(element) ?? 0) + 1
    sizes.set(element, size)
    const parent = element.parentElement
    if (parent) sizes.set(parent, (sizes.get(parent) ?? 0) + size)
  }
  return sizes
}

type Shape = PageShape & { sizes: ReadonlyMap<Element, number> }

const LENGTHS = 'd points x y x1 y1 x2 y2 cx cy r rx ry width height'.split(' ')

function linesIn(all: readonly Element[]): number {
  const numbers = all
    .filter(({ namespaceURI }) => namespaceURI === SVG)
    .flatMap((shape) => LENGTHS.map((name) => shape.getAttribute(name) ?? ''))
    .flatMap((value) => value.match(/\d*\.?\d+(?:e[+-]?\d+)?/gi) ?? [])
  return numbers.reduce((sum, number) => sum + Number(number), 0)
}

function withoutLongWords(element: Element) {
  for (const { name, value } of Array.from(element.attributes))
    if (value.length > MAX_WORDS && TEXT_ATTRIBUTE.test(name)) element.removeAttribute(name)
}

function shapeOf(doc: Document, budget: Budget): Shape {
  const counts = new Map<string, number>()
  const insides = new Map<string, number>()
  const depths = new Map<Element, number>()
  let depth = 1
  let siblings = 1
  const all = Array.from(doc.querySelectorAll('*'))
  for (const element of all) {
    budget.spend(COST.element)
    if (element.attributes.length > PAGE_LIMITS.maxAttributes) throw new NoPage()
    withoutLongWords(element)
    const own = element.parentElement ? (depths.get(element.parentElement) ?? 0) + 1 : 1
    depths.set(element, own)
    depth = Math.max(depth, own)
    siblings = Math.max(siblings, element.childElementCount)
  }
  const sizes = sizesOf(all)
  for (const element of all) {
    budget.spend(0)
    const size = sizes.get(element) ?? 1
    const add = (key: string) => {
      counts.set(key, (counts.get(key) ?? 0) + 1)
      insides.set(key, Math.min(all.length, (insides.get(key) ?? 0) + size))
    }
    add(`tag ${drawnTag(element).toLowerCase()}`)
    if (FIELDS.has(element.localName)) add('tag span')
    if (element.id) add(`id ${element.id}`)
    for (const name of element.classList) add(`class ${name}`)
  }
  const from = (found: Map<string, number>) => (kind: Kind, name: string) => found.get(`${kind} ${name}`) ?? 0
  return {
    elements: all.length,
    depth,
    siblings,
    letters: doc.body.textContent?.length ?? 0,
    lines: () => linesIn(all),
    count: from(counts),
    within: from(insides),
    sizes,
  }
}

function placesInTables(doc: Document): number {
  const sumOf = (elements: Iterable<Element>, name: string) =>
    Array.from(elements).reduce((sum, one) => sum + (Number(spanOf(name, one.getAttribute(name) ?? '')) || 1), 0)
  const rows = doc.querySelectorAll('tr')
  const widest = Array.from(rows).reduce((most, row) => Math.max(most, sumOf(row.children, 'colspan')), 0)
  const columns = Math.max(widest, sumOf(doc.querySelectorAll('col,colgroup'), 'span'))
  return columns * rows.length
}

class PageWriter {
  readonly out: string[] = []
  readonly shown: Element[] = []
  elements = 0
  private tabStops = 0
  leftOut = false
  readonly inline = new Map<Element, string>()
  private pictures = 0
  private readonly css: CssCleaner
  private readonly styles: Styles
  private readonly scrolling: ReadonlySet<Element>
  private readonly sizes: ReadonlyMap<Element, number>
  private readonly budget: Budget

  constructor(
    css: CssCleaner,
    styles: Styles,
    scrolling: ReadonlySet<Element>,
    sizes: ReadonlyMap<Element, number>,
    budget: Budget,
  ) {
    this.css = css
    this.styles = styles
    this.scrolling = scrolling
    this.sizes = sizes
    this.budget = budget
  }

  attributes(element: Element, isButton = false): string {
    let written = isButton ? ' type="button"' : ''
    for (const { name, value } of element.attributes) {
      if (isButton && name === 'type') continue
      const clean = name === 'style' ? this.style(element) : attributeValue(element, name, value)
      if (clean !== null) written += ` ${name}="${escaped(clean)}"`
    }
    if (/^t[dh]$/.test(element.localName)) this.span(element)
    return isButton || this.isPastTheStops(element) ? `${written} tabindex="-1"` : written
  }

  private isPastTheStops(element: Element): boolean {
    const isScroller = this.scrolling.has(element) || scrolls(this.inline.get(element) ?? '')
    return (isScroller || element.localName === 'summary') && ++this.tabStops > PAGE_LIMITS.maxTabStops
  }

  private span(cell: Element) {
    const [across, down] = ['colspan', 'rowspan'].map(
      (name) => Number(spanOf(name, cell.getAttribute(name) ?? '')) || 1,
    )
    if (across * down > 1) this.budget.spend(COST.spanned * across * down)
  }

  private style(element: Element): string {
    const read = this.styles.inline.get(element)
    const clean = read ? this.css.declarations(read, this.sizes.get(element)) : ''
    this.inline.set(element, clean)
    return clean
  }

  children(parent: Element, depth: number) {
    if (depth > PAGE_LIMITS.maxDepth) throw new NoPage()
    for (let child = parent.firstChild; child; child = child.nextSibling) {
      if (child.nodeType === Node.TEXT_NODE) {
        const text = child.nodeValue ?? ''
        if (text.trim() !== '') this.shown.push(parent)
        this.out.push(escaped(text))
      } else if (child.nodeType === Node.ELEMENT_NODE) this.element(child as Element, depth)
    }
  }

  private element(element: Element, depth: number) {
    this.elements++
    const tag = element.localName
    if (SILENT.has(tag)) return
    if (element.namespaceURI === SVG) this.shape(element, depth)
    else if (element.namespaceURI === MATH) {
      if (!FORMULAS.has(tag)) throw new NoPage()
      this.write(element, tag, depth)
    } else if (LEFT_OUT.has(tag)) this.leftOut ||= tag !== 'script' || element.matches(RUNS)
    else if (FIELDS.has(tag)) this.field(element)
    else if (tag === 'img') this.picture(element)
    else if (!element.hasAttribute('popover') && (tag !== 'dialog' || element.hasAttribute('open'))) {
      if (tag === 'progress' || tag === 'meter') this.shown.push(element)
      this.write(element, drawnTag(element), depth)
    }
  }

  private write(element: Element, tag: string, depth: number) {
    this.out.push(`<${tag}${this.attributes(element, tag === 'button')}>`)
    if (VOID.has(tag)) return
    if (tag === 'pre') this.out.push('\n')
    this.children(element, depth + 1)
    this.out.push(`</${tag}>`)
  }

  private shape(element: Element, depth: number) {
    const tag = element.localName
    if (SHAPES.has(tag)) {
      if (!GROUPS.has(tag)) this.shown.push(element)
      this.write(element, tag, depth)
    } else if (tag === 'a' || tag === 'textPath') this.children(element, depth + 1)
    else this.leftOut = true
  }

  private picture(element: Element) {
    const src = element.getAttribute('src')?.trim() ?? ''
    const isKept = this.pictures < PAGE_LIMITS.maxPictures && isPicture(src)
    if (isKept) this.pictures++
    else this.leftOut = true
    if (isKept || element.getAttribute('alt')?.trim()) this.shown.push(element)
    this.out.push(`<img${this.attributes(element)}${isKept ? ` src="${escaped(src)}"` : ''}>`)
  }

  private field(element: Element) {
    const field = drawnField(element)
    if (field.kind === 'hidden') return
    if (field.kind === 'left out') {
      this.leftOut = true
      return
    }
    const attributes = this.attributes(element, field.kind === 'button')
    const tag = `x-${element.localName}`
    this.shown.push(element)
    if (field.kind === 'button') this.out.push(`<button${attributes}>${escaped(field.words)}</button>`)
    else if (field.kind === 'mark')
      this.out.push(`<${tag}${attributes}${field.checked ? ' data-checked=""' : ''}></${tag}>`)
    else if (field.kind === 'level') this.level(element, attributes)
    else {
      const words = escaped(field.words)
      this.out.push(`<${tag}${attributes}>${field.isHint ? `<span data-hint="">${words}</span>` : words}</${tag}>`)
    }
  }

  private level(element: Element, attributes: string) {
    const [min, max] = [Number(element.getAttribute('min') || 0), Number(element.getAttribute('max') || 100)]
    const value = Number(element.getAttribute('value') || (min + max) / 2)
    if (![min, max, value].every((number) => MEASURE.test(String(number)))) throw new NoPage()
    this.out.push(`<meter${attributes} min="${min}" max="${max}" value="${value}"></meter>`)
  }
}

type Styles = { sheets: ReadCss[]; inline: Map<Element, ReadCss> }

function stylesIn(doc: Document, budget: Budget): Styles {
  const elements = Array.from(doc.querySelectorAll('style'))
  if (elements.reduce((size, { textContent }) => size + (textContent?.length ?? 0), 0) > PAGE_LIMITS.maxCss)
    throw new NoPage()
  let left = PAGE_LIMITS.maxCssItems
  const read = (css: string): ReadCss => {
    budget.spend(0)
    const found = readStyles(css, left)
    if (!found) throw new NoPage()
    left -= found.count
    return found
  }
  const sheets = elements.map((element) => {
    const media = element.getAttribute('media')?.trim()
    const sheet = read(element.textContent ?? '')
    return media ? inGroup('media', media, sheet) : sheet
  })
  const styled = Array.from(doc.querySelectorAll('[style]'))
  return { sheets, inline: new Map(styled.map((element) => [element, read(element.getAttribute('style') ?? '')])) }
}

function isFound(doc: Document, selector: string): boolean {
  try {
    return doc.querySelector(selector) !== null
  } catch {
    return true
  }
}

function stylesOf(sheets: readonly ReadCss[], css: CssCleaner): string {
  return sheets.map((sheet) => css.sheet(sheet)).join('')
}

export function isTooLarge(source: string): boolean {
  return (
    source.length > PAGE_LIMITS.maxBytes ||
    marksIn(source) > PAGE_LIMITS.maxMarks ||
    new TextEncoder().encode(source).length > PAGE_LIMITS.maxBytes
  )
}

export function buildPage(source: string, clock = () => performance.now()): BuiltPage | null {
  if (isTooLarge(source) || grownSize(source) > PAGE_LIMITS.maxGrown) return null
  const budget = pageBudget(clock)
  const doc = new DOMParser().parseFromString(source, 'text/html')
  if (doc.body?.localName !== 'body') return null
  const runs = doc.querySelector(RUNS) !== null
  try {
    const shape = shapeOf(doc, budget)
    budget.spend(COST.tablePlace * placesInTables(doc))
    const read = stylesIn(doc, budget)
    const css = cssCleaner(
      [...read.sheets, ...read.inline.values()],
      shape,
      budget,
      (selector) => !runs || isFound(doc, selector),
    )
    const styles = stylesOf(read.sheets, css)
    const page = new PageWriter(css, read, scrollersIn(doc, css.looks, budget), shape.sizes, budget)
    const root = page.attributes(doc.documentElement)
    const body = page.attributes(doc.body)
    page.children(doc.body, 0)
    const leftOut = page.leftOut || runs || css.lostPicture()
    if ((leftOut && page.shown.length === 0) || !isSeen(doc, css.looks, page.shown, page.inline, budget)) return null
    if (
      !readsTheSame(
        styles,
        [...page.inline.values()],
        PAGE_LIMITS.maxCssItems,
        freeBudget(() => budget.spend(0)),
      )
    )
      return null
    const title = titleOf(doc)
    const head = [
      '<meta charset="utf-8">',
      `<meta http-equiv="Content-Security-Policy" content="${PAGE_POLICY}">`,
      '<meta name="referrer" content="no-referrer">',
      '<meta name="viewport" content="width=device-width, initial-scale=1">',
      `<title>${escaped(title ?? '')}</title>`,
      `<style>${BASE}</style><style>${styles}</style><style>${STILL}</style>`,
    ].join('')
    return {
      markup: `<!doctype html><html${root}><head>${head}</head><body${body}>${page.out.join('')}</body></html>`,
      title,
      short: page.elements <= SHORT,
      leftOut,
    }
  } catch (error) {
    if (error instanceof NoPage) return null
    throw error
  }
}
