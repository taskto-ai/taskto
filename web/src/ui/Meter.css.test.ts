import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { expect, test } from 'vitest'

const root = resolve(__dirname, '..')

function files(dir: string, ext: RegExp): string[] {
  return readdirSync(dir).flatMap((name) => {
    const path = join(dir, name)
    if (statSync(path).isDirectory()) return files(path, ext)
    return ext.test(name) && !/\.test\./.test(name) ? [path] : []
  })
}

test('no stylesheet gives a progress bar or a meter an accent-color', () => {
  const offenders: string[] = []
  for (const path of files(root, /\.css$/)) {
    const css = readFileSync(path, 'utf8')
    for (const [, selector, body] of css.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
      if (/progress|meter/.test(selector ?? '') && /accent-color/.test(body ?? '')) offenders.push(path)
    }
  }
  expect(offenders).toEqual([])
})

test('only the Meter draws a progress or meter element', () => {
  const offenders = files(root, /\.tsx$/).filter(
    (path) => !path.endsWith('Meter.tsx') && /<(progress|meter)[\s>]/.test(readFileSync(path, 'utf8')),
  )
  expect(offenders).toEqual([])
})

test('the Meter paints the track and the fill with theme roles through the vendor parts', () => {
  const css = readFileSync(resolve(__dirname, 'Meter.css'), 'utf8')
  for (const part of ['::-webkit-progress-bar', '::-webkit-progress-value', '::-moz-progress-bar']) {
    expect(css).toContain(part)
  }
  expect(css).not.toMatch(/#[0-9a-f]{3,8}\b|rgba?\(|hsla?\(/i)
  expect(css).toContain('var(--color-neutral-soft)')
  expect(css).toContain('var(--color-border-strong)')
  expect(css).toMatch(/--meter-fill:\s*var\(--color-accent\)/)
  expect(css).toMatch(/--meter-edge:\s*var\(--color-accent-edge\)/)
  expect(css).toContain('var(--color-warning)')
  expect(css).toContain('var(--color-danger)')
})
