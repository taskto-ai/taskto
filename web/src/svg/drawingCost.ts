const MAX_DEPTH = 256
const MAX_STYLED_RULES = 500
const PICTURE_COST = 1000
const FILTER_STEP_COST = 50
const GRADIENTS = new Set(['linearGradient', 'radialGradient'])
const REFERENCE = /url\(\s*["']?#([^"')\s]+)/g

type Reference = { id: string; perPoint: boolean; perElement: boolean }
type Size = { elements: number; points: number }

const isHref = (attribute: Attr) => attribute.localName === 'href' || attribute.localName === 'src'

const referencesIn = (property: string, value: string): Reference[] =>
  [...value.matchAll(REFERENCE)].map(([, id]) => ({
    id,
    perPoint: property.startsWith('marker'),
    perElement: property === 'fill' || property === 'stroke',
  }))

const declared = (style: string): Reference[] =>
  style.split(';').flatMap((declaration) => {
    const colon = declaration.indexOf(':')
    return referencesIn(declaration.slice(0, colon).trim().toLowerCase(), declaration.slice(colon + 1))
  })

export function drawingCost(root: Element, limit: number): number {
  const elements = [root, ...root.querySelectorAll('*')]
  if (elements.length > limit) return Number.POSITIVE_INFINITY
  const styled = styledReferences(root, elements)
  if (!styled) return Number.POSITIVE_INFINITY
  const named = new Map<string, Element>()
  for (const element of elements) if (element.id && !named.has(element.id)) named.set(element.id, element)
  const sizes = sizesOf(elements)
  const costs = new Map<Element, number>()

  const cost = (element: Element, depth: number): number => {
    const known = costs.get(element)
    if (known !== undefined) return known
    if (depth > MAX_DEPTH) return Number.POSITIVE_INFINITY
    costs.set(element, 0)
    let total = ownCost(element)
    for (const child of element.children) total += cost(child, depth + 1)
    const references = [...(styled.get(element) ?? [])]
    for (const attribute of element.attributes) {
      if (isHref(attribute) && attribute.value.trim().startsWith('#'))
        references.push({ id: attribute.value.trim().slice(1), perPoint: false, perElement: false })
      else if (attribute.localName === 'style') references.push(...declared(attribute.value))
      else references.push(...referencesIn(attribute.localName, attribute.value))
    }
    const size = sizes.get(element) ?? { elements: 1, points: 0 }
    for (const { id, perPoint, perElement } of references) {
      const target = named.get(id)
      if (!target || GRADIENTS.has(target.localName)) continue
      total += cost(target, depth + 1) * (perPoint ? Math.max(1, size.points) : perElement ? size.elements : 1)
    }
    costs.set(element, total)
    return total
  }
  return cost(root, 0)
}

function ownCost(element: Element): number {
  if (element.localName.startsWith('fe')) return FILTER_STEP_COST
  return [...element.attributes].some((attribute) => isHref(attribute) && /^\s*data:/i.test(attribute.value))
    ? PICTURE_COST
    : 1
}

function sizesOf(elements: Element[]): Map<Element, Size> {
  const sizes = new Map<Element, Size>()
  for (const element of elements.toReversed()) {
    const size = sizes.get(element) ?? { elements: 0, points: 0 }
    size.elements += 1
    size.points += pointsOf(element)
    sizes.set(element, size)
    const parent = element.parentElement
    if (!parent) continue
    const above = sizes.get(parent) ?? { elements: 0, points: 0 }
    above.elements += size.elements
    above.points += size.points
    sizes.set(parent, above)
  }
  return sizes
}

function pointsOf(element: Element): number {
  const path = element.getAttribute('d') ?? element.getAttribute('points')
  if (path === null) return element.localName === 'line' ? 2 : 0
  return Math.ceil((path.match(/\d*\.\d+|\d+/g)?.length ?? 0) / 2)
}

function styledReferences(root: Element, elements: Element[]): Map<Element, Reference[]> | null {
  const found = new Map<Element, Reference[]>()
  let rules = 0
  for (const sheet of elements.filter((element) => element.localName === 'style')) {
    const css = (sheet.textContent ?? '').replace(/\/\*[\s\S]*?(?:\*\/|$)/g, '')
    for (const block of css.split('}')) {
      const open = block.lastIndexOf('{')
      const references = open < 0 ? [] : declared(block.slice(open + 1))
      if (references.length === 0) continue
      if (++rules > MAX_STYLED_RULES) return null
      const selector = block.slice(block.lastIndexOf('{', open - 1) + 1, open).trim()
      for (const element of matching(root, selector)) found.set(element, [...(found.get(element) ?? []), ...references])
    }
  }
  return found
}

function matching(root: Element, selector: string): Element[] {
  try {
    return [...(root.matches(selector) ? [root] : []), ...root.querySelectorAll(selector)]
  } catch {
    return []
  }
}
