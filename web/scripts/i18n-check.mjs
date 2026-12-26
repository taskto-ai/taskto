#!/usr/bin/env node

import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs'
import { dirname, join, relative, sep } from 'node:path'
import { fileURLToPath } from 'node:url'

import { mergeCatalogs } from '../src/i18n/merge.ts'

const rootAt = process.argv.indexOf('--root')
const web = rootAt > 0 ? process.argv[rootAt + 1] : join(dirname(fileURLToPath(import.meta.url)), '..')
const panel = process.argv.includes('--panel')
const PANEL_DIR = 'src/desktopPanel'
const WEB_LOCALES = 'src/i18n/locales'
const SHARED_WITH_PANEL = ['common.json', 'ui.json']
const localesPath = panel ? `${PANEL_DIR}/locales` : WEB_LOCALES
const localesDir = join(web, localesPath)
const REFERENCE = 'en'
const COMMON = 'common'
const MERGE = panel ? '../../../i18n/merge' : '../../merge'
const LANGUAGE_INDEX = `import type { Catalog } from '${MERGE}'
import { mergeModules } from '${MERGE}'

export default mergeModules(import.meta.glob<Catalog>('./**/*.json', { eager: true, import: 'default' }))
`
const PLURAL = /_(zero|one|two|few|many|other)$/
const TAG = /^[a-z]{2,3}(-[A-Z][a-z]{3})?(-([A-Z]{2}|[0-9]{3}))?$/
const verbose = process.argv.includes('--verbose')

const errors = []
const fail = (msg) => errors.push(msg)

function flatten(node, file, prefix = '', out = new Map(), owners = null, groups = null) {
  for (const [k, v] of Object.entries(node)) {
    const key = prefix + k
    if (typeof v === 'string') {
      if (owners) {
        if (owners.has(key)) fail(`${file}: ${key} is also in ${owners.get(key)}`)
        else if (groups?.has(key)) fail(`${file}: ${key} is a message in ${file} and a group in ${groups.get(key)}`)
        owners.set(key, file)
      }
      out.set(key, v)
    } else if (v && typeof v === 'object' && !Array.isArray(v)) {
      if (owners?.has(key)) fail(`${file}: ${key} is a message in ${owners.get(key)} and a group in ${file}`)
      if (groups && !groups.has(key)) groups.set(key, file)
      flatten(v, file, `${key}.`, out, owners, groups)
    } else fail(`${file}: ${key} is neither a message nor a group of them`)
  }
  return out
}

function repeatedNames(text) {
  const repeats = []
  const frames = []
  const path = () =>
    frames
      .slice(0, -1)
      .flatMap((f) => (f.object && f.name !== null ? [f.name] : []))
      .join('.')
  let i = 0
  while (i < text.length) {
    const c = text[i]
    if (c === '"') {
      let end = i + 1
      while (text[end] !== '"') end += text[end] === '\\' ? 2 : 1
      const top = frames[frames.length - 1]
      if (top?.object && top.expectName) {
        const name = JSON.parse(text.slice(i, end + 1))
        const here = [path(), name].filter(Boolean).join('.')
        if (top.names.has(name)) repeats.push(here)
        top.names.add(name)
        top.name = name
        top.expectName = false
      }
      i = end + 1
      continue
    }
    if (c === '{') frames.push({ object: true, names: new Set(), name: null, expectName: true })
    else if (c === '[') frames.push({ object: false })
    else if (c === '}' || c === ']') frames.pop()
    else if (c === ',' && frames[frames.length - 1]?.object) frames[frames.length - 1].expectName = true
    i++
  }
  return repeats
}

function jsonFiles(dir, out = []) {
  for (const name of readdirSync(dir).sort()) {
    const path = join(dir, name)
    if (statSync(path).isDirectory()) jsonFiles(path, out)
    else if (name.endsWith('.json')) out.push(path)
  }
  return out
}

function ownKeys(file, tag, value) {
  const parts = relative(join(localesDir, tag), file).slice(0, -'.json'.length).split(sep)
  const keys = Object.keys(value)
  if (parts.length === 1) {
    if (keys.length !== 1 || keys[0] !== parts[0])
      fail(`${localeFile(tag, file)}: must hold only the group "${parts[0]}"`)
    return
  }
  const [group, area] = parts
  if (keys.length !== 1 || keys[0] !== group) {
    fail(`${localeFile(tag, file)}: must hold only the group "${group}"`)
    return
  }
  if (area === COMMON) {
    for (const [k, v] of Object.entries(value[group] ?? {})) {
      if (typeof v !== 'string')
        fail(
          `${localeFile(tag, file)}: ${group}.${k} is a group: ${group}/${COMMON}.json holds only messages directly under "${group}", a group goes in its own file`,
        )
    }
    return
  }
  const inner = Object.keys(value[group] ?? {})
  if (inner.length !== 1 || inner[0] !== area) fail(`${localeFile(tag, file)}: must hold only "${group}.${area}"`)
}

const localeFile = (tag, file) => relative(web, file) || `${localesPath}/${tag}`

const ownersByTag = new Map()

function checkLanguageIndex(tag) {
  const index = join(localesDir, tag, 'index.ts')
  const label = relative(web, index)
  if (!existsSync(index)) fail(`${label} is missing: copy it from another language, it is the same for all`)
  else if (readFileSync(index, 'utf8') !== LANGUAGE_INDEX) fail(`${label} must be exactly the file every language has`)
}

function load(tag) {
  const dir = join(localesDir, tag)
  const merged = new Map()
  const owners = new Map()
  const groups = new Map()
  const parts = []
  ownersByTag.set(tag, owners)
  for (const path of jsonFiles(dir)) {
    const file = relative(web, path)
    try {
      const text = readFileSync(path, 'utf8')
      const value = JSON.parse(text)
      for (const name of repeatedNames(text)) fail(`${file}: ${name} is written twice in this file`)
      if (!value || typeof value !== 'object' || Array.isArray(value)) {
        fail(`${file}: must be an object`)
        continue
      }
      ownKeys(path, tag, value)
      flatten(value, file, '', merged, owners, groups)
      parts.push(value)
    } catch (e) {
      fail(`${file}: ${e.message}`)
    }
  }
  try {
    mergeCatalogs(parts)
  } catch (e) {
    fail(`${relative(web, dir)}/: the app would refuse to load these files: ${e.message}`)
  }
  return merged
}

function checkImports(dir) {
  const index = join(dir, 'index.ts')
  const label = relative(web, index)
  if (!existsSync(index)) {
    fail(`${label} is missing`)
    return
  }
  const text = readFileSync(index, 'utf8')
  const imported = new Set([...text.matchAll(/^import \w+ from '\.\/([^']+)'$/gm)].map((m) => m[1]))
  const present = new Set()
  for (const name of readdirSync(dir).sort()) {
    const path = join(dir, name)
    if (statSync(path).isDirectory()) {
      present.add(name)
      checkImports(path)
    } else if (name.endsWith('.json')) present.add(name)
  }
  for (const name of present) if (!imported.has(name)) fail(`${label} doesn't import ./${name}`)
  for (const name of imported) if (!present.has(name)) fail(`${label} imports ./${name}, which isn't there`)
  const merged = /export default merge\(([^)]*)\)/.exec(text)
  const listed = merged
    ? merged[1]
        .split(',')
        .map((x) => x.trim())
        .filter(Boolean)
    : []
  const ids = [...text.matchAll(/^import (\w+) from '\.\//gm)].map((m) => m[1])
  for (const id of ids) if (!listed.includes(id)) fail(`${label}: ${id} is imported but not passed to merge()`)
}

const placeholders = (msg) => [...msg.matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort()
const tags = (msg) => [...msg.matchAll(/<(\w+)>/g)].map((m) => m[1]).sort()
const same = (a, b) => a.length === b.length && a.every((x, i) => x === b[i])
const base = (key) => key.replace(PLURAL, '')

const tagsFound = readdirSync(localesDir).filter((f) => statSync(join(localesDir, f)).isDirectory())
for (const name of readdirSync(localesDir)) {
  if (!tagsFound.includes(name))
    fail(`${localesPath}/${name}: a language is a folder of files named by its tag, such as pt-BR/`)
}
for (const tag of tagsFound) {
  if (!TAG.test(tag)) fail(`${localesPath}/${tag}: the name must be a BCP 47 tag such as pt-BR`)
}
if (!tagsFound.includes(REFERENCE)) fail(`${localesPath}/${REFERENCE}/ is missing`)
else checkImports(join(localesDir, REFERENCE))

const reference = load(REFERENCE)
const plurals = new Map()
for (const key of reference.keys()) {
  if (PLURAL.test(key)) plurals.set(base(key), [...(plurals.get(base(key)) ?? []), key])
}
for (const [key, forms] of plurals) {
  if (!forms.includes(`${key}_other`)) fail(`${REFERENCE}/: ${key} has plural forms but no ${key}_other`)
}
function expected(key) {
  const forms = plurals.get(base(key)) ?? [key]
  const msgs = forms.map((f) => reference.get(f)).filter((m) => m !== undefined)
  return {
    placeholders: [...new Set(msgs.flatMap(placeholders))].sort(),
    tags: [...new Set(msgs.flatMap(tags))].sort(),
  }
}

const shared = new Map()
if (panel) {
  for (const name of SHARED_WITH_PANEL) {
    flatten(JSON.parse(readFileSync(join(web, WEB_LOCALES, REFERENCE, name), 'utf8')), name, '', shared)
  }
}
const known = new Set([...reference.keys(), ...shared.keys()].map(base))
function sources(dir, out = []) {
  for (const name of readdirSync(dir)) {
    const path = join(dir, name)
    if (statSync(path).isDirectory()) sources(path, out)
    else if (/\.(ts|tsx)$/.test(name) && !/\.test\.tsx?$/.test(name)) out.push(path)
  }
  return out
}
const inPanel = (file) => relative(web, file).split(sep).join('/').startsWith(`${PANEL_DIR}/`)
for (const file of sources(join(web, panel ? PANEL_DIR : 'src'))) {
  if (inPanel(file) !== panel) continue
  const text = readFileSync(file, 'utf8')
  for (const m of text.matchAll(/\bt(?:\.rich)?\(\s*'([A-Za-z0-9_.]+)'/g)) {
    if (!known.has(m[1])) fail(`${relative(web, file)}: t('${m[1]}') is not a key in the English files`)
  }
}

const codesFile = join(web, '../internal/apierr/codes.go')
let codesText = null
try {
  codesText = readFileSync(codesFile, 'utf8')
} catch {}
const codes = []
if (codesText !== null && !panel) {
  for (const m of codesText.matchAll(/^\s*(Code\w+)\s+Code\b(.*)$/gm)) {
    const value = /^\s*=\s*"([a-z0-9_]+)"/.exec(m[2])
    if (value) codes.push(value[1])
    else fail(`internal/apierr/codes.go: declare ${m[1]} as \`${m[1]} Code = "snake_case"\`, one per line`)
  }
  if (codes.length === 0) fail('internal/apierr/codes.go: no error codes found')
}
for (const code of codes) {
  if (!known.has(`errors.${code}`))
    fail(`en/errors.json: errors.${code} is missing, for the API error code ${code} (internal/apierr/codes.go)`)
}

const tagPatterns = [
  ['internal/auth/locale.go', /localeRe = regexp\.MustCompile\(`([^`]+)`\)/],
  ['web/src/i18n/index.tsx', /const SERVER_TAG = \/(.+)\/\n/],
  ['agent/src/language.ts', /const TAG = \/(.+)\/\n/],
]
const patterns = []
for (const [file, re] of tagPatterns) {
  let text
  try {
    text = readFileSync(join(web, '..', file), 'utf8')
  } catch {
    continue
  }
  const m = re.exec(text)
  if (m) patterns.push([file, m[1]])
  else fail(`${file}: the language tag pattern isn't where this check looks for it`)
}
for (const [file, pattern] of patterns.slice(1)) {
  if (pattern !== patterns[0][1])
    fail(`${file}: the language tag pattern ${pattern} differs from ${patterns[0][0]}'s ${patterns[0][1]}`)
}

const report = []
for (const tag of tagsFound.filter((t) => t !== REFERENCE).sort()) {
  const file = `${tag}/`
  checkLanguageIndex(tag)
  const messages = load(tag)
  const at = (key) => ownersByTag.get(tag).get(key) ?? file
  for (const code of codes) {
    if (!messages.has(`errors.${code}`)) fail(`${file}: errors.${code} is missing, for the API error code ${code}`)
  }
  const categories = new Intl.PluralRules(tag).resolvedOptions().pluralCategories
  for (const [key, msg] of messages) {
    const b = base(key)
    if (PLURAL.test(key) ? !plurals.has(b) : !reference.has(key)) {
      fail(`${at(key)}: ${key} is not in the English files (renamed or removed there?)`)
      continue
    }
    const want = expected(key)
    const got = placeholders(msg).filter((p, i, all) => all.indexOf(p) === i)
    const extra = got.filter((p) => !want.placeholders.includes(p))
    if (extra.length) fail(`${at(key)}: ${key} has {${extra.join('}, {')}}, which English doesn't fill in`)
    const missing = want.placeholders.filter((p) => !got.includes(p) && !(PLURAL.test(key) && p === 'count'))
    if (missing.length) fail(`${at(key)}: ${key} leaves out {${missing.join('}, {')}}, which English shows`)
    if (!same([...new Set(tags(msg))].sort(), want.tags)) {
      fail(`${at(key)}: ${key} has the tags <${tags(msg).join('>, <')}>, English <${want.tags.join('>, <')}>`)
    }
  }
  for (const key of plurals.keys()) {
    const have = categories.filter((c) => messages.has(`${key}_${c}`))
    if (have.length === 0) continue
    const missing = categories.filter((c) => c !== 'zero' && !messages.has(`${key}_${c}`))
    if (missing.length)
      fail(`${at(key)}: ${key} lacks the plural forms ${missing.map((c) => `${key}_${c}`).join(', ')}`)
  }
  const untranslated = [...reference.keys()].filter((key) => {
    if (!PLURAL.test(key)) return !messages.has(key)
    return !categories.some((c) => messages.has(`${base(key)}_${c}`))
  })
  const unique = [...new Set(untranslated.map((k) => (PLURAL.test(k) ? base(k) : k)))]
  report.push({ tag, total: new Set([...reference.keys()].map(base)).size, missing: unique })
}

console.log(`Translations${panel ? ' of the desktop panel' : ''} (English is the reference):`)
for (const { tag, total, missing } of report) {
  const done = total - missing.length
  console.log(
    `  ${tag}: ${done} of ${total} messages translated${missing.length ? `, ${missing.length} ${missing.length === 1 ? 'shows' : 'show'} in English` : ''}`,
  )
  const shown = verbose ? missing : missing.slice(0, 10)
  for (const key of shown) console.log(`    untranslated: ${key}`)
  if (shown.length < missing.length)
    console.log(`    … and ${missing.length - shown.length} more (--verbose lists them)`)
}
if (errors.length) {
  console.error(`\n${errors.length} problem${errors.length === 1 ? '' : 's'}:`)
  for (const e of errors) console.error(`  ${e}`)
  process.exit(1)
}
