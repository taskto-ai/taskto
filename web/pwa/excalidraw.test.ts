import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect, test } from 'vitest'
import {
  assetPath,
  DEVICE_FONTS,
  excalidraw,
  excalidrawPackage,
  isExcalidraw,
  keptLocale,
  problems,
  withoutDeviceFonts,
  withoutHosts,
} from './excalidraw'
import { precacheEntries } from './plugin'

const web = join(import.meta.dirname, '..')
const { root, version } = excalidrawPackage(web)
const dist = join(root, 'dist/prod')
const code = readdirSync(dist)
  .filter((name) => name.endsWith('.js'))
  .map((name) => readFileSync(join(dist, name), 'utf8'))

test.each([
  ['/taskto/node_modules/@excalidraw/excalidraw/dist/dev/index.js', true],
  ['C:\\taskto\\node_modules\\@excalidraw\\excalidraw\\dist\\dev\\index.js', true],
  ['C:\\taskto\\node_modules\\react\\index.js', false],
])('%s is Excalidraw’s: %s', (id, expected) => {
  expect(isExcalidraw(id)).toBe(expected)
})

test('the package still names its fonts and its fallback the way the build looks for them', () => {
  expect(code.some((source) => source.includes('./fonts/') && source.includes('.woff2'))).toBe(true)
  expect(code.some((source) => source.includes('`https://esm.sh/'))).toBe(true)
})

test('no font or service would be asked of another server, and no font is missing', () => {
  const has = (path: string) => existsSync(join(dist, path))
  for (const source of code) expect(problems(withoutHosts(source, assetPath(version)), has)).toEqual([])
})

test.each(['prod', 'dev'])('the %s package never registers the fonts left to the device', (build) => {
  const folder = join(root, 'dist', build)
  const sources = readdirSync(folder)
    .filter((name) => name.endsWith('.js'))
    .map((name) => readFileSync(join(folder, name), 'utf8'))
  const [source] = sources.filter((text) => text.includes('./fonts/Xiaolai/'))
  const spreads = (text: string) => text.match(/\.\.\.[\w$]+\)/g)?.length ?? 0
  const patched = withoutDeviceFonts(source)
  expect(spreads(source) - spreads(patched)).toBe(DEVICE_FONTS.length)
  expect(patched).toMatch(/"Liberation Sans",\s*\)/)
  expect(patched).toMatch(/"Nunito",\s*\.\.\./)
})

test('a package that registers its fonts another way stops the build', () => {
  expect(() => withoutDeviceFonts('var a="./fonts/Xiaolai/x.woff2";use(a)')).toThrow('Xiaolai')
})

test('only the fonts left to the device may be missing', () => {
  const none = () => false
  expect(problems('a="./fonts/Xiaolai/x.woff2",b="./fonts/Liberation/y.woff2"', none)).toEqual([])
  expect(problems('a="./fonts/Xiaolai2/x.woff2"', none)).toEqual(['fonts/Xiaolai2/x.woff2 is not in the package'])
})

test('a missing font and a public host are both reported', () => {
  expect(problems('a="./fonts/Nunito/new.woff2"', () => false)).toEqual([
    'fonts/Nunito/new.woff2 is not in the package',
  ])
  expect(problems('a=`https://esm.sh/x`', () => true)).toEqual(['the bundle names https://esm.sh'])
  expect(problems('a="https://json.excalidraw.com/api"', () => true)).toEqual([
    'the bundle names https://json.excalidraw.com',
  ])
})

test('only the languages of taskto are built, the others are English', () => {
  const files = readdirSync(join(dist, 'locales'))
  const source = (tag: string) => `./locales/${files.find((name) => name.startsWith(`${tag}-`))}`
  expect(keptLocale(source('pt-BR'), files)).toBeNull()
  expect(keptLocale(source('en'), files)).toBeNull()
  expect(keptLocale(source('de-DE'), files)).toMatch(/^en-/)
  expect(keptLocale('./chunk-ABCDEFGH.js', files)).toBeNull()
})

test('the bundler resolves the locale that replaces another, so its module has one name on every system', () => {
  const [{ resolveId }] = excalidraw(web)
  if (typeof resolveId !== 'function') throw new Error('resolveId is not a function')
  const german = readdirSync(join(dist, 'locales')).find((name) => name.startsWith('de-DE-'))
  const importer = join(dist, 'index.js')
  const resolve = (source: string, from: string) => ({ source, from })
  expect(Reflect.apply(resolveId, { resolve }, [`./locales/${german}`, importer, {}])).toEqual({
    source: expect.stringMatching(/^\.\/locales\/en-/),
    from: importer,
  })
})

test('the whiteboard and its fonts are not downloaded until a board is opened', () => {
  const files = [
    'index.html',
    'assets/index-1.js',
    'assets/excalidraw/canvas-1.js',
    `${assetPath(version).slice(1)}fonts/a.woff2`,
  ]
  expect(precacheEntries(files)).toEqual(['/assets/index-1.js', '/index.html'])
})
