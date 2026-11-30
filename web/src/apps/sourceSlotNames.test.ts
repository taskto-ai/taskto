import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { DataModel } from '@a2ui/web_core/v0_9'
import { expect, test } from 'vitest'

const source = readFileSync(resolve(__dirname, '../../../internal/apps/data_sources.go'), 'utf8')
const shared = [...(source.match(/unbindableNames = \[\]string\{([^}]*)\}/)?.[1] ?? '').matchAll(/"([^"]+)"/g)].map(
  (m) => m[1],
)

function binds(name: string): boolean {
  try {
    const model = new DataModel({})
    model.set(`/_sources/${name}`, { used_bytes: 7 })
    return model.get(`/_sources/${name}/used_bytes`) === 7
  } catch {
    return false
  }
}

test('the names the server refuses for a data source slot are exactly the ones the renderer cannot bind', () => {
  expect(shared.length).toBeGreaterThan(0)
  const candidates = [...new Set([...shared, ...Object.getOwnPropertyNames(Object.prototype), 'prototype', 'usage'])]
  const refusedByRenderer = candidates.filter((name) => !binds(name)).sort()
  expect(refusedByRenderer).toEqual([...shared].sort())
})

test('a name that looks like a refused one still binds', () => {
  for (const name of ['construct', 'proto', 'usage', 'storage_2']) expect(binds(name), name).toBe(true)
})
