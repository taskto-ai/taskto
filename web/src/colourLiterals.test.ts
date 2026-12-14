import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'
import { expect, test } from 'vitest'

const root = import.meta.dirname

function screens(dir: string): string[] {
  return readdirSync(dir).flatMap((name) => {
    const path = join(dir, name)
    if (statSync(path).isDirectory()) return name === 'themes' ? [] : screens(path)
    return /\.tsx$/.test(name) && !/\.test\.tsx$/.test(name) ? [path] : []
  })
}

test('no screen paints with a colour literal: every colour is a theme role', () => {
  const found: string[] = []
  for (const path of screens(root)) {
    const code = readFileSync(path, 'utf8')
    if (/#[0-9a-fA-F]{3,8}\b|\brgba?\(|\bhsla?\(/.test(code)) found.push(relative(root, path))
  }
  expect(found).toEqual([])
})
