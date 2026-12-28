import { type Language, LanguageDescription } from '@codemirror/language'
import { languages } from '@codemirror/language-data'
import { highlightCode, tagHighlighter, tags } from '@lezer/highlight'
import { onSessionChange } from '../session'
import { SYNTAX_TAGS } from './syntax'

export interface Part {
  text: string
  look: string
}

export const MAX_CHARS = 20_000
export const MAX_LINE = 2_000
export const MAX_PARTS = 2_000
export const PARSE_MS = 25
const ALWAYS_PARSED = 500
const MAX_KEPT = 1_000_000

const highlighter = tagHighlighter([
  ...Object.entries(SYNTAX_TAGS).map(([look, tag]) => ({ tag, class: look })),
  { tag: tags.inserted, class: 'inserted' },
  { tag: tags.deleted, class: 'deleted' },
])

const found = new Map<string, LanguageDescription | null>()

function find(lang: string): LanguageDescription | null {
  let language = found.get(lang)
  if (language === undefined) {
    language =
      LanguageDescription.matchLanguageName(languages, lang, false) ??
      LanguageDescription.matchFilename(languages, `code.${lang}`)
    found.set(lang, language)
  }
  return language
}

export const languageName = (lang: string): string => find(lang)?.name ?? lang

export async function loadLanguage(lang: string): Promise<void> {
  await find(lang)?.load()
}

const kept = new Map<string, Part[] | null>()
let keptSize = 0

function forget() {
  kept.clear()
  keptSize = 0
}

onSessionChange(forget)

function keep(key: string, parts: Part[] | null) {
  kept.set(key, parts)
  keptSize += key.length
  for (const oldest of kept.keys()) {
    if (keptSize <= MAX_KEPT) break
    kept.delete(oldest)
    keptSize -= oldest.length
  }
}

function parse(code: string, language: Language): ReturnType<Language['parser']['parse']> | null {
  const end = performance.now() + PARSE_MS
  const parsing = language.parser.startParse(code)
  let tree = parsing.advance()
  while (!tree) {
    if (parsing.parsedPos > ALWAYS_PARSED && performance.now() > end) return null
    tree = parsing.advance()
  }
  return tree
}

class TooManyParts extends Error {}

function split(code: string, language: Language): Part[] | null {
  const tree = parse(code, language)
  if (!tree) return null
  const parts: Part[] = []
  const add = (text: string, look: string) => {
    const last = parts.at(-1)
    if (last && (last.look === look || text === '\n')) last.text += text
    else if (parts.length === MAX_PARTS) throw new TooManyParts()
    else parts.push({ text, look })
  }
  highlightCode(code, tree, highlighter, add, () => add('\n', ''))
  return parts
}

export function highlight(code: string, lang: string): Part[] | null {
  const support = find(lang)?.support
  if (!support || code.length > MAX_CHARS || code.split('\n').some((line) => line.length > MAX_LINE)) return null
  const key = `${lang}\n${code}`
  const before = kept.get(key)
  if (before !== undefined) return before
  let parts: Part[] | null = null
  try {
    parts = split(code, support.language)
  } catch {}
  keep(key, parts)
  return parts
}
