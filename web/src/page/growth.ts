const lowerCase = (name: string) => name.replace(/[A-Z]/g, (letter) => letter.toLowerCase())
const names = (text: string) => new Set(text.trim().split(/\s+/))
const REBUILT = names('a b big code em font i nobr s small strike strong tt u')
const BLOCKS = names(`address applet area article aside base basefont bgsound blockquote body button caption center
  col colgroup dd desc details dir div dl dt fieldset figcaption figure footer foreignobject form frame frameset h1 h2
  h3 h4 h5 h6 head header hgroup html li listing main marquee math menu mi mn mo ms mtext annotation-xml nav noscript
  object ol p pre search section select summary svg table tbody td template tfoot th thead title tr ul`)
const EMPTY = names('area base basefont bgsound col frame')
const ENDS_BY_ITSELF = names('dd dt li p tbody td tfoot th thead tr')
const RAW = new Map(
  Array.from(names('iframe noembed noframes script style textarea title xmp'), (name) => [
    name,
    new RegExp(`</${name}(?=[\\t\\n\\f\\r />])`, 'gi'),
  ]),
)
const MAY_NOT_BE_RAW = names('math select svg template')
const MOST_ENDED = 10
const MOST_ALIKE = 3
const REBUILT_AT_A_WRONG_END = 8
const LETTERS_AN_ELEMENT = 50
const SPACE = /[\t\n\f\r ]/
const NAME_END = /[\t\n\f\r />]/g
const VALUE_END = /[\t\n\f\r >]/g
const ATTRIBUTE_END = /[\t\n\f\r />=]/g

function endOf(pattern: RegExp, text: string, from: number): number {
  pattern.lastIndex = from
  return pattern.exec(text)?.index ?? text.length
}

function endOfTag(source: string, from: number): number {
  let at = from
  const skipSpaces = () => {
    while (at < source.length && SPACE.test(source[at])) at++
  }
  while (at < source.length) {
    skipSpaces()
    if (source[at] === '>') return at + 1
    if (source[at] === '/') {
      at++
      continue
    }
    at = endOf(ATTRIBUTE_END, source, at + 1)
    skipSpaces()
    if (source[at] !== '=') continue
    at++
    skipSpaces()
    const quote = source[at]
    if (quote === '"' || quote === "'") {
      const end = source.indexOf(quote, at + 1)
      at = end < 0 ? source.length : end + 1
    } else at = endOf(VALUE_END, source, at)
  }
  return source.length
}

function endOfComment(source: string, at: number): number {
  if (source.startsWith('<!-->', at)) return at + 5
  if (source.startsWith('<!--->', at)) return at + 6
  const end = /--!?>/g
  end.lastIndex = at + 4
  return end.exec(source) ? end.lastIndex : source.length
}

class OpenTags {
  size = 0
  private readonly tags: { name: string; text: string }[] = []
  private readonly alike = new Map<string, number>()
  private readonly holding = new Map<string, number>()

  private count(name: string, change: number) {
    this.holding.set(name, (this.holding.get(name) ?? 0) + change)
  }

  has(name: string): boolean {
    return (this.holding.get(name) ?? 0) > 0
  }

  mayNotBeRaw(): boolean {
    return Array.from(MAY_NOT_BE_RAW).some((name) => this.has(name))
  }

  open(name: string, text: string) {
    this.tags.push({ name, text })
    this.count(name, 1)
    if (!REBUILT.has(name)) return
    const alike = (this.alike.get(text) ?? 0) + 1
    this.alike.set(text, alike)
    if (alike <= MOST_ALIKE) this.size += text.length + LETTERS_AN_ELEMENT
  }

  private pop() {
    const last = this.tags.pop()
    if (!last) return
    this.count(last.name, -1)
    if (!REBUILT.has(last.name)) return
    const alike = this.alike.get(last.text) ?? 0
    this.alike.set(last.text, alike - 1)
    if (alike <= MOST_ALIKE) this.size -= last.text.length + LETTERS_AN_ELEMENT
  }

  close(name: string): boolean {
    let at = this.tags.length - 1
    if (!REBUILT.has(name))
      for (let ended = 0; ended < MOST_ENDED; ended++) {
        const open = this.tags[at]?.name ?? ''
        if (open === name || !ENDS_BY_ITSELF.has(open)) break
        at--
      }
    if (this.tags[at]?.name !== name) return false
    while (this.tags.length > at) this.pop()
    return true
  }
}

function mostGrown(source: string): number {
  const marks = source.split('<').length
  return source.length + 2 * marks * (source.length + LETTERS_AN_ELEMENT * marks) * (1 + REBUILT_AT_A_WRONG_END)
}

export function grownSize(source: string): number {
  const open = new OpenTags()
  let size = source.length
  let at = 0
  while (at < source.length) {
    const next = source.indexOf('<', at)
    if (next !== at) size += open.size
    if (next < 0) break
    if (source.startsWith('<!--', next)) {
      at = endOfComment(source, next)
      continue
    }
    const isEnd = source[next + 1] === '/'
    const start = next + (isEnd ? 2 : 1)
    if (!/[a-z]/i.test(source[start] ?? '')) {
      if (source.startsWith('<![CDATA[', next) && (open.has('svg') || open.has('math'))) return mostGrown(source)
      const isLeftOut = isEnd || /[!?]/.test(source[start] ?? '')
      if (!isLeftOut) size += open.size
      const end = source.indexOf('>', start)
      at = !isLeftOut ? start : end < 0 ? source.length : end + 1
      continue
    }
    const nameEnd = endOf(NAME_END, source, start)
    const name = lowerCase(source.slice(start, nameEnd))
    at = endOfTag(source, nameEnd)
    size += open.size
    if (isEnd) {
      if (!open.close(name) && REBUILT.has(name)) size += open.size * REBUILT_AT_A_WRONG_END
      continue
    }
    if (name === 'plaintext' || name === 'frameset') return mostGrown(source)
    const rawEnd = RAW.get(name)
    if (rawEnd) {
      const inside = source.slice(at, endOf(rawEnd, source, at))
      if (inside.includes('<') && open.mayNotBeRaw()) return mostGrown(source)
      if (name === 'script' && inside.includes('<!--') && inside.toLowerCase().includes('<script'))
        return mostGrown(source)
      at += inside.length
    } else if (REBUILT.has(name) || (BLOCKS.has(name) && !EMPTY.has(name))) {
      if (/^(?:a|nobr)$/.test(name) && open.has(name)) size += open.size * REBUILT_AT_A_WRONG_END
      open.open(name, source.slice(next, at))
    }
  }
  return size
}
