import { type Budget, COST, freeBudget } from './budget'
import { type Declared, declared, type Item, type ReadCss, readCss } from './cssItems'
import { type PageShape, readSelector, type Selector } from './cssSelector'
import {
  cssTokens,
  isMark,
  isSpace,
  nameOf,
  openingBy,
  partsOf,
  type Token,
  trimmed,
  writtenName,
  writtenToken,
  writtenTokens,
} from './cssTokens'
import { grownSize, isKnownCall, isPlainNumber, sharedNames, writtenValue } from './cssValue'

const MAX_SHARED_VALUE = 400
const MAX_NESTING = 8
const MAX_CUSTOM = 200
const MAX_EXPANDED = 4000
const MAX_CONTENT = 700
const MAX_CHAIN = 50
const MAX_NESTED_SELECTORS = 4000
const MAX_NESTED_TOKENS = 1000
const MAX_PARENTS = 3
const MAX_APPEARING = 100
const LETTERS_A_LAYER = 20
const BLUR_A_LAYER = 50
const STEPS_A_FIND = 30
const FINEST_DASH = 1
const MAX_POINTS = 24
const LARGEST_COUNT = 999

const PROPERTIES = new Set(
  `all color color-scheme opacity display visibility position top right bottom left z-index float clear box-sizing box-shadow
  width height min-width min-height max-width max-height inline-size block-size min-inline-size min-block-size
  max-inline-size max-block-size aspect-ratio object-fit object-position overflow overflow-x overflow-y
  overflow-wrap word-wrap word-break word-spacing white-space letter-spacing line-height line-break hyphens
  tab-size direction unicode-bidi writing-mode vertical-align quotes content counter-reset counter-increment
  counter-set cursor pointer-events user-select gap row-gap column-gap order align-content align-items align-self
  justify-content justify-items justify-self place-content place-items place-self table-layout
  caption-side empty-cells clip-path transform transform-origin transform-style translate rotate scale
  perspective perspective-origin backface-visibility isolation accent-color fill fill-opacity fill-rule stroke
  stroke-width stroke-opacity stroke-linecap stroke-linejoin stroke-dasharray stroke-dashoffset stop-color
  stop-opacity dominant-baseline paint-order -webkit-background-clip -webkit-text-fill-color
  -webkit-text-stroke -webkit-text-stroke-width
  -webkit-text-stroke-color -webkit-line-clamp -webkit-box-orient container container-type container-name`.split(/\s+/),
)
const FAMILIES =
  /^(?:margin|padding|border|outline|background|font|text|flex|grid|list-style|inset|animation|transition)(?:-[a-z-]+)?$/
const MOVES = /^(?:animation|transition)/
const PLACES = /^grid-(?:row|column|area)(?:-start|-end)?$/
const PAINT = /^#[\w-]+$/
const PLACE_OF_PICTURE =
  /^(?:none|center|cover|contain|left|right|top|bottom|(?:no-)?repeat(?:-[xy])?|fixed|scroll|local)$/
const HAS_PICTURE = /^(?:background|background-image)$/
const HAS_BACKGROUND = /^background(?:-color|-image)?$/
const EFFECTS = new Set(['opacity', 'transform', 'rotate', 'scale', 'translate', 'clip-path', 'isolation'])
const DRAWS = /shadow$|^(?:background|border-image|list-style|content)/
const COPIED = /^(?:all|box-shadow|clip-path|background|border-image|list-style|content|animation|transition)/
const GROUPS = new Set(['media', 'supports', 'container', 'layer'])
const KEYFRAMES = new Set(['keyframes', '-webkit-keyframes'])
const NONE: Token = { kind: 'name', value: 'none' }
const SPACE: Token = { kind: 'space' }
const BAD: Token = { kind: 'bad' }
type NumberToken = Extract<Token, { kind: 'number' }>
const ALONE: PageShape = {
  elements: 1,
  depth: 1,
  siblings: 1,
  letters: 1,
  lines: () => 1,
  count: () => 1,
  within: () => 1,
}

const isPicture = (token: Token | undefined): boolean => token?.kind === 'url'

function withPictures(tokens: readonly Token[]): Token[] {
  const whole: Token[] = []
  for (let at = 0; at < tokens.length; at++) {
    const token = tokens[at]
    if (token.kind !== 'call' || token.value.toLowerCase() !== 'url') {
      whole.push(token)
      continue
    }
    const inside: Token[] = []
    for (let open = 1; open > 0 && at + 1 < tokens.length; ) {
      open = openingBy(tokens[++at], open)
      if (open > 0) inside.push(tokens[at])
    }
    const [address, more] = trimmed(inside)
    whole.push(address?.kind === 'text' && !more ? { kind: 'url', value: address.value } : BAD)
  }
  return whole
}

export function cleanValue(written: string): string | null {
  const value = writtenValue(trimmed(cssTokens(written).tokens))
  return value !== null && writtenValue(cssTokens(value).tokens) === value ? value : null
}

function shadowLayers(shadow: readonly Token[]): number {
  const sizes = shadow.map((token) => (token.kind === 'number' ? Math.abs(token.value) : 0))
  return 1 + Math.floor(Math.max(0, ...sizes) / BLUR_A_LAYER)
}

const isNone = (value: readonly Token[]): boolean => value.length === 1 && nameOf(value[0]) === 'none'

const isDash = ({ value, unit }: NumberToken): boolean =>
  value === 0 || (value >= FINEST_DASH && /^(?:px)?$/i.test(unit))

function meanDash(value: readonly Token[]): number {
  const dashes = value.filter((token) => token.kind === 'number').map((token) => token.value)
  return dashes.reduce((sum, dash) => sum + dash, 0) / dashes.length || Number.POSITIVE_INFINITY
}

const pointsIn = (value: readonly Token[]): number => value.filter((token) => isMark(token, ',')).length

function writtenGroup(head: readonly Token[]): string | null {
  const tokens: Token[] = []
  let open = 0
  for (const token of head.slice(1)) {
    open = openingBy(token, open)
    if (open < 0) return null
    const last = tokens.at(-1)
    if (isMark(token, '=') && last?.kind === 'mark' && isMark(last, '<>'))
      tokens[tokens.length - 1] = { kind: 'mark', value: `${last.value}=` }
    else if (isSpace(token) || token.kind === 'name' || isPlainNumber(token) || isKnownCall(token)) tokens.push(token)
    else if (isMark(token, '():.,><=/*+-')) tokens.push(token)
    else return null
  }
  return open === 0 ? `${writtenToken(head[0])} ${writtenTokens(tokens)}`.trimEnd() : null
}

function writtenStep(head: readonly Token[]): string | null {
  const steps = partsOf(head).map(([step, more]) => {
    if (more) return null
    if (/^(?:from|to)$/.test(nameOf(step))) return nameOf(step)
    return step?.kind === 'number' && step.unit === '%' && isPlainNumber(step) ? writtenToken(step) : null
  })
  return steps.every((step) => step !== null) ? steps.join(',') : null
}

function writtenFrames(head: readonly Token[]): string | null {
  const [name, more] = trimmed(head.slice(1))
  return name?.kind === 'name' && !more ? `${writtenToken(head[0])} ${writtenName(name.value)}` : null
}

const wordIn = (one: Declared | null, name: string) => (one?.name === name ? nameOf(one.value[0]) : '')

function opacityOf(body: readonly Item[]): number | null {
  for (const { head } of body) {
    const one = declared(head)
    if (one?.name === 'opacity' && one.value.length === 1 && one.value[0].kind === 'number') return one.value[0].value
  }
  return null
}

function staysAway(body: readonly Item[]): boolean {
  return body.some(({ head }) => {
    const one = declared(head)
    return (
      /^(?:fixed|absolute)$/.test(wordIn(one, 'position')) ||
      wordIn(one, 'display') === 'none' ||
      wordIn(one, 'visibility') === 'hidden' ||
      wordIn(one, 'pointer-events') === 'none'
    )
  })
}

function firstLook(sheets: readonly ReadCss[]) {
  const values = new Map<string, Token[][]>()
  const faded = new Set<string>()
  const look = ({ head, body }: Item) => {
    const one = body ? null : declared(head)
    if (one?.name.startsWith('--')) {
      const known = values.get(one.name)
      if (known) known.push(one.value)
      else values.set(one.name, [one.value])
    }
    if (body && opacityOf(body) === 0 && !staysAway(body))
      for (const part of partsOf(head)) {
        const selector = readSelector(part, ALONE)
        if (selector) faded.add(selector.text)
      }
    body?.forEach(look)
  }
  for (const { items } of sheets) items.forEach(look)

  const sizes = new Map<string, number>()
  const sizeOf = (name: string, depth = 0): number => {
    const known = sizes.get(name)
    if (known !== undefined) return known
    if (depth > MAX_CHAIN) return Number.POSITIVE_INFINITY
    sizes.set(name, Number.POSITIVE_INFINITY)
    let size = 0
    for (const value of values.get(name) ?? [])
      size = Math.max(
        size,
        grownSize(value, (used) => sizeOf(used, depth + 1)),
      )
    sizes.set(name, size)
    return size
  }
  return { faded, sizeOf: (name: string) => sizeOf(name) }
}

export type Look = { selector: string; css: string; always: boolean; steps: number }
type Place = { elements: number; reach: number; pay: (units: number) => void }

export interface CssCleaner {
  sheet: (css: ReadCss) => string
  declarations: (css: ReadCss, reach?: number) => string
  looks: readonly Look[]
  lostPicture: () => boolean
}

export function readStyles(css: string, maxItems: number): ReadCss | null {
  return readCss(css, maxItems, MAX_NESTING)
}

export function inGroup(name: string, condition: string, { items, count }: ReadCss): ReadCss {
  const head: Token[] = [{ kind: 'at', value: name }, SPACE, ...trimmed(cssTokens(condition).tokens)]
  return { items: [{ head, body: items }], count: count + 1 }
}

export function cssCleaner(
  sheets: readonly ReadCss[],
  page: PageShape = ALONE,
  budget: Budget = freeBudget(),
  isUsed: (selector: string) => boolean = () => true,
): CssCleaner {
  const { faded, sizeOf } = firstLook(sheets)
  const looks: Look[] = []
  let custom = MAX_CUSTOM
  let nestedLeft = MAX_NESTED_SELECTORS
  let appearing = MAX_APPEARING
  let framed = 0
  let moved = 0
  let lostPicture = false

  const withoutPicture = (name: string, value: Token[]): Token[] => {
    if (!value.some(isPicture)) return value
    lostPicture = true
    if (!name.startsWith('--') && !HAS_PICTURE.test(name)) return []
    const isPlace = (token: Token) =>
      isPicture(token) || isSpace(token) || token.kind === 'number' || isMark(token, ',/')
    if (!name.startsWith('--') && value.every((token) => isPlace(token) || PLACE_OF_PICTURE.test(nameOf(token))))
      return []
    return value.map((token) => (isPicture(token) ? NONE : token))
  }

  const isBounded = (name: string, value: Token[], written: string): boolean => {
    if (COPIED.test(name) && value.some((token) => nameOf(token) === 'inherit')) return false
    const isShared = name.startsWith('--') || sharedNames(value).length > 0
    if (isShared && written.length > MAX_SHARED_VALUE) return false
    if (grownSize(value, sizeOf) > (name === 'content' ? MAX_CONTENT : MAX_EXPANDED)) return false
    if (name.startsWith('grid') && value.some((one) => one.kind === 'number' && !one.unit && one.value > LARGEST_COUNT))
      return false
    if (
      name.startsWith('grid') &&
      value.some((one) => one.kind === 'number' && !one.unit && one.value < -LARGEST_COUNT)
    )
      return false
    if (name === 'clip-path') return !isShared && pointsIn(value) < MAX_POINTS
    if (name !== 'stroke-dasharray') return !PLACES.test(name) || !isShared
    return !isShared && !value.some((one) => one.kind === 'call' || (one.kind === 'number' && !isDash(one)))
  }

  const costOf = (name: string, value: Token[], { elements, reach }: Place): number => {
    if (isNone(value)) return 0
    if (name === 'stroke-dasharray') {
      const mean = meanDash(value)
      return mean === Number.POSITIVE_INFINITY
        ? 0
        : (COST.dash + COST.shortDash / mean) * reach + (COST.line * page.lines()) / mean
    }
    if (name === 'clip-path') return (COST.effect + COST.point * pointsIn(value)) * elements
    if (EFFECTS.has(name)) return COST.effect * elements
    if (/^(?:border|outline)/.test(name) && value.some((token) => /^(?:dotted|dashed)$/.test(nameOf(token))))
      return COST.effect * elements
    if (!DRAWS.test(name)) return 0
    const shadows = name.endsWith('shadow') ? partsOf(value).reduce((sum, one) => sum + shadowLayers(one), 0) : 0
    const gradients = value.filter((token) => token.kind === 'call' && /gradient$/i.test(token.value)).length
    const shared = sharedNames(value).reduce((size, used) => size + sizeOf(used), 0) / LETTERS_A_LAYER
    const layers = shadows + gradients + Math.floor(shared)
    if (name === 'text-shadow') return layers * (COST.layer * reach + COST.letter * page.letters)
    return COST.layer * layers * elements
  }

  const move = ({ elements, reach }: Place) => {
    moved += reach
    budget.spend(COST.moving * elements + framed * reach)
  }

  const isPaidFor = (name: string, value: Token[], place: Place): boolean => {
    if (/^transition(?:-duration)?$/.test(name)) {
      const cost = COST.moving * place.elements
      if (cost > budget.left() / 2) return false
      budget.spend(cost)
    } else if (/^animation(?:-name)?$/.test(name) && !isNone(value)) move(place)
    place.pay(costOf(name, value, place))
    return true
  }

  const declaration = ({ head }: Item, place: Place): { name: string; css: string } | null => {
    const one = declared(head)
    if (!one) return null
    const { name } = one
    const isCustom = name.startsWith('--')
    if (!isCustom && !PROPERTIES.has(name) && !FAMILIES.test(name)) return null
    const pictured = withPictures(one.value)
    const end = one.important && !MOVES.test(name) ? '!important;' : ';'
    const [first, more] = pictured
    if ((name === 'fill' || name === 'stroke') && first?.kind === 'url' && !more && PAINT.test(first.value))
      return { name, css: `${name}:url(${first.value})${end}` }
    const value = withoutPicture(name, pictured)
    const isLayer = name === 'z-index' && value.length === 1
    const written = writtenValue(
      value,
      (token) => isLayer && token.kind === 'number' && /^-?\d{1,10}$/.test(token.written),
    )
    if (written === null || !isBounded(name, value, written) || (isCustom && --custom < 0)) return null
    if (!isPaidFor(name, value, place)) return null
    return { name, css: `${writtenName(name)}:${written}${end}` }
  }

  const declarations = (list: readonly Item[], place: Place): string => {
    const own = list.filter(({ body }) => !body)
    const clean = own.map((item) => declaration(item, place)).filter((one) => one !== null)
    const css = clean.map((one) => one.css).join('')
    const wasCovered =
      own.some(({ head }) => withPictures(head).some(isPicture)) &&
      own.some(({ head }) => head.some((token) => nameOf(token) === 'cover'))
    return wasCovered && !clean.some(({ name }) => HAS_BACKGROUND.test(name)) ? `background-color:gray;${css}` : css
  }

  const nested = (part: Token[], parent: Token[]): Token[] =>
    part.some((token) => isMark(token, '&'))
      ? part.flatMap((token) => (isMark(token, '&') ? parent : [token]))
      : [...parent, SPACE, ...part]

  type Written = { tokens: Token[]; selector: Selector }

  const known = (tokens: Token[]): Written[] => {
    const selector = tokens.length > MAX_NESTED_TOKENS ? null : readSelector(tokens, page)
    if (selector) budget.steps(selector.candidates * selector.weight)
    return selector ? [{ tokens, selector }] : []
  }

  const stepsToFind = (all: readonly Written[]): number =>
    all.reduce((sum, { selector }) => sum + page.elements + selector.candidates * (selector.weight + STEPS_A_FIND), 0)

  const selectorsOf = (head: Token[], parents: Written[] | null, appears: boolean): Written[] => {
    const written = partsOf(head).flatMap((part) => {
      if (!parents) return known(part)
      nestedLeft -= parents.length
      if (nestedLeft < 0 || part.filter((token) => isMark(token, '&')).length > MAX_PARENTS) return []
      return parents.flatMap(({ tokens }) => known(nested(part, tokens)))
    })
    if (!appears) return written
    return written.flatMap((one) => {
      const end = one.tokens.length - 2
      if (end < 1 || !isMark(one.tokens[end], '.') || isSpace(one.tokens[end - 1])) return [one]
      const [before] = known(one.tokens.slice(0, end))
      if (!before || !faded.has(before.selector.text) || --appearing < 0) return [one]
      budget.steps(stepsToFind([one]))
      return isUsed(one.selector.source) ? [one] : [one, before]
    })
  }

  const block = (body: Item[], parents: Written[] | null, always: boolean): string => {
    const elements = parents?.reduce((sum, one) => sum + one.selector.candidates, 0) ?? 0
    const reach = parents?.reduce((sum, one) => sum + one.selector.reach, 0) ?? 0
    budget.steps(elements * body.length)
    const css = parents ? declarations(body, { elements, reach, pay: budget.spend }) : ''
    const selector = css && parents?.map((one) => one.selector.text).join(',')
    if (selector && parents) {
      looks.push({
        selector: parents.map((one) => one.selector.source || '*').join(','),
        css,
        always,
        steps: stepsToFind(parents),
      })
    }
    return (selector ? `${selector}{${css}}` : '') + body.map((item) => rule(item, parents, always)).join('')
  }

  const addFrame = (units: number) => {
    framed += units
    budget.spend(units * moved)
  }

  const rule = ({ head, body }: Item, parents: Written[] | null, always: boolean): string => {
    const at = head[0]?.kind === 'at' ? head[0].value.toLowerCase() : ''
    if (!body) {
      const layers = !parents && at === 'layer' ? writtenGroup(head) : null
      return layers ? `${layers};` : ''
    }
    if (KEYFRAMES.has(at)) {
      const frames = writtenFrames(head)
      const steps = body.map((step) => {
        const place = step.body && writtenStep(step.head)
        const css = step.body ? declarations(step.body, { elements: 1, reach: 1, pay: addFrame }) : ''
        return place ? `${place}{${css}}` : ''
      })
      return frames ? `${frames}{${steps.join('')}}` : ''
    }
    if (at !== '') {
      const group = GROUPS.has(at) ? writtenGroup(head) : null
      const inside = group && block(body, parents, always && at === 'layer')
      return inside ? `${group}{${inside}}` : ''
    }
    const selectors = selectorsOf(head, parents, (opacityOf(body) ?? 0) > 0)
    return selectors.length > 0 ? block(body, selectors, always) : ''
  }

  return {
    sheet: ({ items }) => items.map((item) => rule(item, null, true)).join(''),
    declarations: ({ items }, reach = 1) => declarations(items, { elements: 1, reach, pay: budget.spend }),
    looks,
    lostPicture: () => lostPicture,
  }
}

export function readsTheSame(
  sheet: string,
  inline: readonly string[],
  maxItems: number,
  budget = freeBudget(),
): boolean {
  const most = maxItems * 3
  const read = [sheet, ...inline].map((css) => readCss(css, most, MAX_NESTING + 1))
  if (!read.every((one) => one !== null)) return false
  const again = cssCleaner(read, ALONE, budget)
  return again.sheet(read[0]) === sheet && inline.every((css, at) => again.declarations(read[at + 1]) === css)
}
