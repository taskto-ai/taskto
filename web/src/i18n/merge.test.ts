import { describe, expect, it } from 'vitest'
import { type Catalog, mergeCatalogs } from './merge'

describe('mergeCatalogs', () => {
  it('refuses a key that would reach an object prototype', () => {
    for (const key of ['__proto__', 'constructor', 'prototype']) {
      const part = JSON.parse(`{"boards":{"${key}":{"polluted":"yes"}}}`) as Catalog
      expect(() => mergeCatalogs([part])).toThrow(`boards.${key}`)
    }
    expect(({} as Record<string, unknown>).polluted).toBeUndefined()
  })

  it('still merges groups split across files', () => {
    expect(mergeCatalogs([{ boards: { a: 'A' } }, { boards: { b: 'B' } }])).toEqual({ boards: { a: 'A', b: 'B' } })
  })
})
