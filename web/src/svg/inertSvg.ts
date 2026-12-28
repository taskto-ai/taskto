import { rasterType } from '../knowledge/preview/raster'

const XLINK = 'http://www.w3.org/1999/xlink'
const MAX_STYLE = 250_000
const REMOVED = new Set(['script', 'iframe', 'frame', 'object', 'embed', 'link', 'meta', 'base', 'template'])
const PICTURES = new Set(['image', 'img', 'feimage'])
const ANIMATIONS = new Set(['animate', 'set'])
const ANIMATED =
  /^(?:x|y|x1|y1|x2|y2|cx|cy|r|rx|ry|fx|fy|dx|dy|d|points|width|height|offset|opacity|visibility|display|color|fill|stroke|rotate|(?:fill|stroke|stop|flood)-(?:opacity|color)|stroke-(?:width|dasharray|dashoffset)|gradientTransform|viewBox|stdDeviation|scale|baseFrequency|seed)$/
const ADDRESSES = new Set(
  'href src srcset background poster action formaction data ping cite longdesc lowsrc dynsrc manifest base'.split(' '),
)
const WORDS = /^(?:id|class|title|alt|label|lang|name|role|(?:data|aria)-.*)$/
const OUTSIDE_ADDRESS = /url\((?!\s*["']?#)\s*(?:"[^"]*"|'[^']*'|[^)"']*)\s*\)?/gi
const OUTSIDE_IMPORT = /@import\s*(?:none|"[^"]*"|'[^']*')[^;}]*;?/gi
const MOVING_ELEMENT = /^(?:animate.*|set|discard|marquee|progress)$/i
const KEYFRAMES = /@(?:-\w+-)?keyframes\b[^{}@]*\{(?:[^{}]*\{[^{}]*\})*[^{}]*\}/gi
const MOVING_DECLARATION = /(?<![\w.#-])(?:-(?:webkit|moz|ms|o)-)?(?:animation|transition)[\w-]*\s*:[^;}]*/gi
const UNCHECKED =
  /\\|@import|url\((?!\s*["']?#)|(?:path|image|image-set|src|cross-fade|element)\(|(?:filter|mask[\w-]*|clip-path|all)\s*:\s*inherit/i

export function cleanStyle(css: string): string | null {
  const clean = css
    .replace(/\/\*[\s\S]*?(?:\*\/|$)/g, ' ')
    .replace(OUTSIDE_ADDRESS, 'none')
    .replace(OUTSIDE_IMPORT, ' ')
  return UNCHECKED.test(clean) ? null : clean
}

export function makeInert(root: Element): boolean {
  const notes = root.ownerDocument.createTreeWalker(
    root,
    NodeFilter.SHOW_COMMENT | NodeFilter.SHOW_PROCESSING_INSTRUCTION,
  )
  const unseen: ChildNode[] = []
  while (notes.nextNode()) unseen.push(notes.currentNode as ChildNode)
  for (const note of unseen) note.remove()
  let style = 0
  for (const element of [root, ...root.querySelectorAll('*')]) {
    const tag = element.localName.toLowerCase()
    if (REMOVED.has(tag) || (ANIMATIONS.has(tag) && !harmlessAnimation(element))) {
      element.remove()
      continue
    }
    if (tag === 'style') {
      const text = element.textContent ?? ''
      style += text.length
      const css = style > MAX_STYLE ? null : cleanStyle(text)
      if (css === null) return false
      element.textContent = css
    }
    for (let at = element.attributes.length - 1; at >= 0; at--)
      if (!inertAttribute(element, tag, element.attributes[at])) return false
  }
  return true
}

function stillStyle(css: string): string {
  return css.replace(KEYFRAMES, ' ').replace(MOVING_DECLARATION, ' ')
}

export function holdStill(root: Element): void {
  for (const element of [root, ...root.querySelectorAll('*')]) {
    if (MOVING_ELEMENT.test(element.localName)) {
      element.remove()
      continue
    }
    if (element.localName.toLowerCase() === 'style') element.textContent = stillStyle(element.textContent ?? '')
    const style = element.getAttribute('style')
    if (style !== null) element.setAttribute('style', stillStyle(style))
  }
}

function harmlessAnimation(element: Element): boolean {
  return (
    ANIMATED.test(element.getAttribute('attributeName') ?? '') &&
    ![...element.attributes].some(({ value }) => /url\(|\\/i.test(value))
  )
}

function inertAttribute(element: Element, tag: string, attribute: Attr): boolean {
  const name = attribute.localName.toLowerCase()
  if (attribute.prefix === 'xmlns' || name === 'xmlns') return true
  if (name.startsWith('on')) {
    element.removeAttributeNode(attribute)
    return true
  }
  if (ADDRESSES.has(name)) {
    const address = attribute.value.replace(/[\t\n\r]/g, '').trim()
    if (name === 'href' || name === 'src') {
      if (address.startsWith('#')) return true
      if (PICTURES.has(tag) && /^data:/i.test(address)) return safePicture(address)
    }
    element.removeAttributeNode(attribute)
    return true
  }
  if (WORDS.test(name) || (attribute.namespaceURI !== null && attribute.namespaceURI !== XLINK)) return true
  if (name === 'style' || /[\\(]/.test(attribute.value)) {
    const clean = cleanStyle(attribute.value)
    if (clean === null) return false
    if (clean !== attribute.value) attribute.value = clean
  }
  return !(/^(?:filter|mask|clip-path)$/.test(name) && attribute.value.trim() === 'inherit')
}

export function safePicture(address: string): boolean {
  const data = /^data:image\/(?:png|jpe?g);base64,/i.exec(address)
  if (!data) return false
  const text = atob(address.slice(data[0].length))
  const bytes = new Uint8Array(text.length)
  for (let at = 0; at < text.length; at++) bytes[at] = text.charCodeAt(at)
  return rasterType(bytes.buffer) !== null
}
