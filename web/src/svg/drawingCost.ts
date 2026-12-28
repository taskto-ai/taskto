const XLINK = 'http://www.w3.org/1999/xlink'
const MAX_SELECTOR = 2000
const MAX_BLOCKS = 32
const MAX_DEPTH = 256
const MAX_STYLE_CHECKS = 200_000
const PICTURE_COST = 250
const FILTER_STEP_COST = 50
const GRADIENTS = new Set(['linearGradient', 'radialGradient'])
const HOLDERS = new Set(['pattern', 'marker', 'mask'])
const LINES = new Set(['path', 'line', 'polyline', 'polygon'])
const PAINTED = /url\(\s*["']?#([^"')\s]+)|(?:blur|drop-shadow)\(/gi
const BORROWED = /context-(?:fill|stroke)/
const NUMBERS_PER_POINT: Record<string, number> = { h: 1, v: 1, c: 6, s: 4, q: 4, a: 5 }

type Use = 'once' | 'elements' | 'lines' | 'points' | 'all'
type Reference = { id: string | undefined; use: Use }
type Drawn = { elements: number; lines: number; points: number }

function timesOf(property: string): Use {
  if (property === 'fill' || property === 'stroke') return 'elements'
  if (property === 'marker-start' || property === 'marker-end') return 'lines'
  if (property.startsWith('marker')) return 'points'
  return property.startsWith('--') ? 'all' : 'once'
}

function addReferences(into: Reference[], property: string, value: string) {
  if (value.includes('('))
    for (const [, id] of value.matchAll(PAINTED)) into.push({ id, use: timesOf(property.trim().toLowerCase()) })
}

function addDeclared(into: Reference[], declarations: string) {
  if (declarations.includes('('))
    for (const declaration of declarations.split(';')) {
      const colon = declaration.indexOf(':')
      if (colon > 0) addReferences(into, declaration.slice(0, colon), declaration.slice(colon + 1))
    }
}

export function drawingCost(root: Element, limit: number): number {
  const over = Number.POSITIVE_INFINITY
  const elements = [root, ...root.querySelectorAll('*')]
  if (elements.length > limit) return over
  const references = new Map<Element, Reference[]>()
  if (!addStyled(root, elements, references, limit)) return over
  const named = new Map<string, Element>()
  for (const element of elements) if (element.id && !named.has(element.id)) named.set(element.id, element)
  const isGradient = (id: string | undefined) =>
    id !== undefined && GRADIENTS.has(named.get(decoded(id))?.localName ?? '')
  const inherits = new Set<Element>()
  let countsPoints = false
  let patterns = false
  let borrowed = false
  for (const element of elements) {
    patterns ||= element.localName === 'pattern'
    if (element.localName === 'style') borrowed ||= BORROWED.test(element.textContent ?? '')
    const own = references.get(element) ?? []
    for (const { name, value } of element.attributes) {
      if (name === 'style') addDeclared(own, value)
      else addReferences(own, name, value)
      borrowed ||= BORROWED.test(value)
    }
    countsPoints ||= own.some(({ use }) => use === 'points' || use === 'all')
    if (own.length > 0) references.set(element, own)
    const parent = element.parentElement
    if (parent && inherits.has(parent)) {
      if (HOLDERS.has(element.localName)) return over
      inherits.add(element)
    } else if (own.some(({ id, use }) => use !== 'once' && !isGradient(id))) inherits.add(element)
  }
  if (borrowed && patterns) return over

  const sizes = new Map<Element, Drawn>()
  const drawn = (element: Element, depth: number): Drawn => {
    const known = sizes.get(element)
    if (known) return known
    const size = {
      elements: 1,
      lines: LINES.has(element.localName) ? 1 : 0,
      points: countsPoints ? pointsOf(element) : 0,
    }
    if (depth > MAX_DEPTH) return { elements: over, lines: over, points: over }
    sizes.set(element, { elements: 0, lines: 0, points: 0 })
    const add = (part: Drawn) => {
      size.elements += part.elements
      size.lines += part.lines
      size.points += part.points
    }
    for (let child = element.firstElementChild; child; child = child.nextElementSibling) add(drawn(child, depth + 1))
    const target = named.get(fragmentOf(element))
    if (target) add(drawn(target, depth + 1))
    sizes.set(element, size)
    return size
  }

  const costs = new Map<Element, number>()
  const cost = (element: Element, depth: number): number => {
    const known = costs.get(element)
    if (known !== undefined) return known
    if (depth > MAX_DEPTH) return over
    costs.set(element, 0)
    let total = ownCost(element)
    for (let child = element.firstElementChild; child; child = child.nextElementSibling) {
      total += cost(child, depth + 1)
      if (total > limit) return over
    }
    const target = named.get(fragmentOf(element))
    if (target) total += cost(target, depth + 1)
    for (const { id, use } of references.get(element) ?? []) {
      const painted = id === undefined ? undefined : named.get(decoded(id))
      if (id !== undefined && (!painted || GRADIENTS.has(painted.localName))) continue
      const each = painted ? Math.max(1, cost(painted, depth + 1)) : FILTER_STEP_COST
      total += each * timesDrawn(use, use === 'once' ? null : drawn(element, 0))
      if (total > limit) return over
    }
    costs.set(element, total)
    return total
  }
  return cost(root, 0)
}

function timesDrawn(use: Use, size: Drawn | null): number {
  if (use === 'once' || !size) return 1
  return Math.max(1, use === 'all' ? size.elements + size.points : size[use])
}

function hrefOf(element: Element): string {
  return element.getAttribute('href') ?? element.getAttributeNS(XLINK, 'href') ?? element.getAttribute('src') ?? ''
}

function fragmentOf(element: Element): string {
  const address = hrefOf(element).trim()
  return address.startsWith('#') ? decoded(address.slice(1)) : ''
}

function decoded(id: string): string {
  return id.includes('%') ? decodeURIComponent(id) : id
}

function ownCost(element: Element): number {
  if (element.localName.startsWith('fe')) return FILTER_STEP_COST
  return /^\s*data:/i.test(hrefOf(element)) ? PICTURE_COST : 1
}

function pointsOf(element: Element): number {
  if (element.localName === 'line') return 2
  let points = 0
  for (const name of ['d', 'points', 'values', 'from', 'to', 'by']) {
    const text = element.getAttribute(name)
    if (text) points += pointsIn(text)
  }
  return points
}

function pointsIn(text: string): number {
  let points = 0
  let numbers = 0
  let perPoint = 2
  let inNumber = false
  let hasDot = false
  for (let at = 0; at < text.length; at++) {
    const code = text.charCodeAt(at)
    if (code >= 48 && code <= 57) {
      if (!inNumber) numbers++
      inNumber = true
    } else if (code === 46) {
      if (inNumber && hasDot) inNumber = false
      hasDot = true
    } else {
      inNumber = false
      hasDot = false
      if (code > 64 && code !== 69 && code !== 101) {
        points += Math.ceil(numbers / perPoint) + (code === 90 || code === 122 ? 1 : 0)
        numbers = 0
        perPoint = NUMBERS_PER_POINT[text.charAt(at).toLowerCase()] ?? 2
      }
    }
  }
  return points + Math.ceil(numbers / perPoint)
}

function addStyled(root: Element, elements: Element[], into: Map<Element, Reference[]>, limit: number): boolean {
  let left = limit
  let checks = MAX_STYLE_CHECKS
  for (const sheet of elements) {
    if (sheet.localName !== 'style' || !sheet.textContent?.includes('(')) continue
    const css = sheet.textContent
      .replace(/(url\(\s*)(?:"([^"\n]*)"|'([^'\n]*)')/gi, '$1$2$3')
      .replace(/"[^"\n\r\f]*"|'[^'\n\r\f]*'/g, '')
    if (/["']/.test(css)) return false
    const open: string[] = []
    for (const [, text, end] of css.matchAll(/([^{};]*)([{};]|$)/g)) {
      if (end === '{') {
        if (open.push(text.trim()) > MAX_BLOCKS) return false
        continue
      }
      const found: Reference[] = []
      addDeclared(found, text)
      if (found.length > 0) {
        const selector = open.findLast((prelude) => !prelude.startsWith('@'))
        if (!selector || open.some((prelude) => /^@[\w-]*keyframes/i.test(prelude))) return false
        for (const candidate of widened(selector)) {
          checks -= elements.length + 100
          if (checks < 0) return false
          const matched = [...root.querySelectorAll(candidate)]
          if (root.matches(candidate)) matched.push(root)
          left -= matched.length * found.length
          if (left < 0) return false
          for (const element of matched) {
            const known = into.get(element)
            if (known) known.push(...found)
            else into.set(element, [...found])
          }
        }
      }
      if (end === '}') open.pop()
    }
  }
  return true
}

function widened(selector: string): Set<string> {
  if (selector.length > MAX_SELECTOR) return new Set(['*'])
  let plain = selector.replace(/\[[^\]]*\]/g, ':any')
  while (/\([^()]*\)/.test(plain)) plain = plain.replace(/\([^()]*\)/g, '')
  return new Set(
    plain.split(',').map((part) => {
      const last = (
        part
          .trim()
          .split(/[\s>+~|]+/)
          .at(-1) ?? ''
      ).replace(/:+[\w-]+/g, '')
      return /^(?:\*|[a-z][\w-]*)?(?:[.#][a-z_][\w-]*)*$/i.test(last) && last ? last : '*'
    }),
  )
}
