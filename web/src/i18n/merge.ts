export type Catalog = { [key: string]: string | Catalog }

type Intersect<U> = (U extends unknown ? (part: U) => void : never) extends (part: infer I) => void ? I : never

export function mergeCatalogs(parts: readonly Catalog[]): Catalog {
  const out: Catalog = {}
  for (const part of parts) add(out, part, '')
  return out
}

const RESERVED = new Set(['__proto__', 'constructor', 'prototype'])

function add(target: Catalog, source: Catalog, path: string): void {
  for (const [key, value] of Object.entries(source)) {
    const here = path ? `${path}.${key}` : key
    if (RESERVED.has(key)) throw new Error(`i18n: ${here} is not a name a message can have`)
    const current = Object.hasOwn(target, key) ? target[key] : undefined
    if (typeof value === 'string') {
      if (current !== undefined) throw new Error(`i18n: ${here} is in two files`)
      target[key] = value
      continue
    }
    if (typeof current === 'string') throw new Error(`i18n: ${here} is a message in one file and a group in another`)
    const group = current ?? {}
    target[key] = group
    add(group, value, here)
  }
}

export function merge<T extends Catalog[]>(...parts: T): Intersect<T[number]> {
  return mergeCatalogs(parts) as Intersect<T[number]>
}

export function mergeModules(modules: Record<string, Catalog>): Catalog {
  return mergeCatalogs(
    Object.entries(modules)
      .sort(([a], [b]) => a.localeCompare(b))
      .map(([, catalog]) => catalog),
  )
}
