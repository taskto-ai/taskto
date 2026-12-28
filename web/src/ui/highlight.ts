import { LanguageDescription } from '@codemirror/language'
import { languages } from '@codemirror/language-data'
import { highlightCode, tagHighlighter, tags } from '@lezer/highlight'
import { onSessionChange } from '../session'
import { SYNTAX_TAGS } from './syntax'

export interface Part {
  text: string
  look: string
}

export const MAX_HIGHLIGHTED = 50_000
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

const kept = new Map<string, Part[]>()
let keptSize = 0

function forget() {
  kept.clear()
  keptSize = 0
}

onSessionChange(forget)

function keep(key: string, parts: Part[]) {
  kept.set(key, parts)
  keptSize += key.length
  for (const oldest of kept.keys()) {
    if (keptSize <= MAX_KEPT) break
    kept.delete(oldest)
    keptSize -= oldest.length
  }
}

export function highlight(code: string, lang: string): Part[] | null {
  const support = find(lang)?.support
  if (!support || code.length > MAX_HIGHLIGHTED) return null
  const key = `${lang}\n${code}`
  const before = kept.get(key)
  if (before) return before
  const parts: Part[] = []
  const add = (text: string, look: string) => {
    const last = parts.at(-1)
    if (last && (last.look === look || text === '\n')) last.text += text
    else parts.push({ text, look })
  }
  try {
    highlightCode(code, support.language.parser.parse(code), highlighter, add, () => add('\n', ''))
  } catch {
    return null
  }
  keep(key, parts)
  return parts
}
