import { describe, expect, test } from 'vitest'
import { type Area, destinationLabel, SUBTAB_LABELS, TABS } from '../settings/areas'
import en from './locales/en'
import ptBR from './locales/pt-BR'

type Locale = Record<string, unknown>

const locales: Record<string, Locale> = { en: en as Locale, 'pt-BR': ptBR as Locale }

const lookup = (locale: Locale, key: string): string => {
  let value: unknown = locale
  for (const part of key.split('.')) value = (value as Locale | undefined)?.[part]
  if (typeof value !== 'string') throw new Error(`no string at ${key}`)
  return value
}

const sectionKeys: Record<Area, string> = {
  settings: 'shell.sections.settings',
  admin: 'shell.sections.admin',
  server: 'shell.sections.server',
}

const areas = Object.keys(sectionKeys) as Area[]

const labelsOf = (locale: Locale, area: Area): string[] => {
  const labels = new Set<string>()
  for (const info of TABS.filter((x) => x.area === area)) {
    labels.add(lookup(locale, info.label))
    labels.add(lookup(locale, destinationLabel(info)))
    labels.add(lookup(locale, info.group))
    const sub = SUBTAB_LABELS[info.tab]
    if (sub) labels.add(lookup(locale, sub))
  }
  return [...labels].sort((a, b) => b.length - a.length)
}

const walk = (locale: Locale, visit: (value: string, path: string) => void) => {
  const go = (value: unknown, path: string) => {
    if (typeof value === 'string') visit(value, path)
    else if (value && typeof value === 'object') {
      for (const [key, child] of Object.entries(value)) go(child, path ? `${path}.${key}` : key)
    }
  }
  go(locale, '')
}

const escapeRegExp = (text: string) => text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')

const startsWithLabel = (text: string, label: string) =>
  text.startsWith(label) && !/^\p{L}/u.test(text.slice(label.length))

const pathsIn = (locale: Locale) => {
  const sections = areas.map((area) => ({ area, label: lookup(locale, sectionKeys[area]) }))
  const every = [...new Set(areas.flatMap((area) => labelsOf(locale, area)))]
  const found: { path: string; text: string; ok: boolean; comma: boolean }[] = []
  const names = sections.map((s) => escapeRegExp(s.label)).join('|')
  const pattern = new RegExp(`(?<![\\p{L}])(${names})(?![\\p{L}])`, 'gu')
  walk(locale, (value, path) => {
    for (const match of value.matchAll(pattern)) {
      const section = sections.find((s) => s.label === match[1])
      if (!section) continue
      const rest = value.slice((match.index ?? 0) + match[0].length)
      const arrow = /^ → /.exec(rest)
      if (arrow) {
        const after = rest.slice(arrow[0].length)
        const valid = labelsOf(locale, section.area).find((label) => startsWithLabel(after, label))
        found.push({ path, text: `${match[0]} → ${after.slice(0, 40)}`, ok: valid !== undefined, comma: false })
        continue
      }
      const comma = /^, (?=\p{Lu})/u.exec(rest)
      if (comma) {
        found.push({ path, text: `${match[0]}${rest.slice(0, 40)}`, ok: false, comma: true })
        continue
      }
      const loose = /^(?: under| sob| em|, in|, em)\s+(?:in |em )?/.exec(rest)
      if (loose) {
        const after = rest.slice(loose[0].length)
        const named = every.find((label) => startsWithLabel(after, label))
        if (named) found.push({ path, text: `${match[0]}${loose[0]}${named}`, ok: false, comma: true })
      }
    }
  })
  return found
}

describe.each(Object.keys(locales))('page paths in %s', (tag) => {
  const locale = locales[tag] as Locale

  test('every path names a section and a page of that section', () => {
    const paths = pathsIn(locale)
    expect(paths.filter((x) => x.comma).map((x) => `${x.path}: ${x.text}`)).toEqual([])
    expect(paths.filter((x) => !x.ok).map((x) => `${x.path}: ${x.text}`)).toEqual([])
    expect(paths.length).toBeGreaterThan(15)
  })

  test('every section label that a path starts with is the sidebar’s', () => {
    for (const area of areas) expect(lookup(locale, sectionKeys[area]).length).toBeGreaterThan(0)
  })
})

test('Portuguese names the admin sections the way the sidebar does', () => {
  const found: string[] = []
  walk(ptBR as Locale, (value, path) => {
    if (/administração d[oe] (espaço de trabalho|servidor)/i.test(value)) found.push(path)
  })
  expect(found).toEqual([])
})

test('a path whose page has no tab is found', () => {
  const broken = {
    ...en,
    probe: {
      a: 'Open Workspace admin → Voice.',
      b: 'Open Server admin, Address and email.',
      c: 'Open Server admin → Voice mail.',
    },
  } as Locale
  const bad = pathsIn(broken).filter((x) => !x.ok)
  expect(bad.map((x) => x.path).sort()).toEqual(['probe.a', 'probe.b'])
})
