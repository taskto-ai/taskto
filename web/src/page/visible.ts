import type { Budget } from './budget'
import type { Look } from './cleanCss'

const HIDDEN = [
  { off: /(?:^|;)display:none/, on: /(?:^|;)display:(?!none)/ },
  { off: /(?:^|;)visibility:(?:hidden|collapse)/, on: /(?:^|;)visibility:visible/ },
  {
    off: /(?:^|;)opacity:0?\.?0*%?(?:;| *!)/,
    on: /(?:^|;)(?:opacity:(?:1|0?\.0*[1-9]|\d*[1-9]\d*%|var|calc)|animation)/,
  },
]
const PAINTS = /(?:^|;)(?:(?:background|border|box-shadow|outline)[\w-]*:(?!none|0|transparent)|content:["'][^"'])/

const SCROLLS = /(?:^|;)overflow(?:-[xy])?:(?!hidden|visible|clip)/

function find(doc: Document, { selector, steps }: Look, budget: Budget): Element[] {
  budget.steps(steps)
  try {
    return Array.from(doc.querySelectorAll(selector))
  } catch {
    return []
  }
}

export const scrolls = (css: string): boolean => SCROLLS.test(css)

export function scrollersIn(doc: Document, looks: readonly Look[], budget: Budget): Set<Element> {
  return new Set(looks.filter(({ css }) => scrolls(css)).flatMap((look) => find(doc, look, budget)))
}

export function isSeen(
  doc: Document,
  looks: readonly Look[],
  shown: readonly Element[],
  inlineStyles: ReadonlyMap<Element, string>,
  budget: Budget,
): boolean {
  const styled = Array.from(inlineStyles, ([element, css]) => ({ element, css }))
  const off = new Set<Element>(doc.querySelectorAll('[hidden]'))
  for (const { off: hides, on } of HIDDEN) {
    const inline = styled.filter(({ css }) => hides.test(css)).map(({ element }) => element)
    const rules = looks.filter(({ css, always }) => always && hides.test(css))
    const others = looks.filter(({ css }) => on.test(css))
    const hidden = new Set(rules.flatMap((look) => find(doc, look, budget)))
    if (hidden.size > 0) {
      for (const look of others) for (const element of find(doc, look, budget)) hidden.delete(element)
      for (const { element, css } of styled) if (on.test(css)) hidden.delete(element)
    }
    for (const element of [...hidden, ...inline]) off.add(element)
  }
  const isOff = (element: Element | null): boolean => {
    for (let at = element; at; at = at.parentElement) if (off.has(at)) return true
    return false
  }
  if (shown.length > 0) return shown.some((element) => !isOff(element))
  const paints = (element: Element) => element !== doc.body && element !== doc.documentElement && !isOff(element)
  return (
    styled.some(({ element, css }) => PAINTS.test(css) && paints(element)) ||
    looks.filter(({ css }) => PAINTS.test(css)).some((look) => find(doc, look, budget).some(paints))
  )
}
