import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join } from 'node:path'
import { expect, test } from 'vitest'

function sources(dir: string): string[] {
  return readdirSync(dir).flatMap((name) => {
    const path = join(dir, name)
    if (statSync(path).isDirectory()) return sources(path)
    return /\.(ts|tsx)$/.test(name) && !/\.test\.tsx?$/.test(name) ? [path] : []
  })
}

test('the Word library and the archive reader are only ever asked for by a dynamic import', () => {
  const root = join(__dirname, '..', '..')
  const mentions = sources(root)
    .map((file) => ({ file: file.slice(root.length + 1), text: readFileSync(file, 'utf8') }))
    .filter(({ text }) => /docx-preview|jszip/.test(text))
  expect(mentions.map(({ file }) => file).sort()).toEqual([
    'knowledge/preview/archive.ts',
    'knowledge/preview/docx.ts',
    'shell/diagnostics.ts',
  ])
  const text = Object.fromEntries(mentions.map(({ file, text }) => [file, text]))
  expect(text['shell/diagnostics.ts']).toContain("await import('jszip')")
  expect(text['shell/diagnostics.ts']).not.toMatch(/^import .*jszip/m)
  expect(text['knowledge/preview/docx.ts']).toContain("await import('docx-preview')")
  expect(text['knowledge/preview/docx.ts']).not.toMatch(/jszip/)
  expect(text['knowledge/preview/archive.ts']).toContain("await import('jszip')")
  expect(text['knowledge/preview/archive.ts']).not.toMatch(/^import .*jszip/m)
  expect(text['knowledge/preview/docx.ts']).not.toMatch(/^import .*docx-preview/m)
})
