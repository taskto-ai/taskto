import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { expect, test } from 'vitest'
import { DEFERRED_STYLESHEET, deferStylesheets, PLACEHOLDER, precacheEntries, pwa, renderServiceWorker } from './plugin'

const template = `const VERSION = ${PLACEHOLDER.version}\nconst PRECACHE = ${PLACEHOLDER.precache}\n`

const build = [
  'index.html',
  'manifest.webmanifest',
  'icons/icon-192.png',
  'icons/icon.svg',
  'assets/index-abc123.js',
  'assets/index-abc123.css',
  'assets/AppsPage-def456.js',
  'assets/pt-BR-ghi789.js',
  'assets/index-abc123.js.map',
  'assets/zxing_reader-jkl012.wasm',
  'assets/zxing_writer-mno345.wasm',
  'assets/docx-preview-pqr678.js',
  'assets/jszip.min-stu901.js',
  'assets/jszip.min-vwx234.js',
  'assets/pdf-abc456.js',
  'assets/pdf.worker.min-def789.mjs',
  'vendor/novnc/core/rfb.js',
  'assets/THIRD_PARTY_NOTICES.txt',
  'sw.js',
]

test('precaches the page, public files and every chunk, lazy ones included', () => {
  const entries = precacheEntries(build)
  expect(entries).toContain('/index.html')
  expect(entries).toContain('/manifest.webmanifest')
  expect(entries).toContain('/icons/icon-192.png')
  expect(entries).toContain('/assets/AppsPage-def456.js')
  expect(entries).toContain('/assets/pt-BR-ghi789.js')
  expect(entries).toContain('/assets/index-abc123.css')
  expect(entries).toContain('/assets/zxing_reader-jkl012.wasm')
})

test('precaches the lazy settings chunk and its stylesheet, so Settings opens with no connection', () => {
  const files = [
    ...build,
    'assets/SettingsPage-xyz123.js',
    'assets/SettingsPage-xyz123.css',
    'assets/Members-uvw456.js',
  ]
  const entries = precacheEntries(files)
  expect(entries).toContain('/assets/SettingsPage-xyz123.js')
  expect(entries).toContain('/assets/SettingsPage-xyz123.css')
  expect(entries).toContain('/assets/Members-uvw456.js')
})

test("leaves out the QR writer's .wasm: drawing the two-factor secret needs the server anyway", () => {
  expect(precacheEntries(build).some((e) => e.includes('zxing_writer'))).toBe(false)
})

test("leaves out the Word preview's chunk: it is fetched the first time a Word file is opened", () => {
  const entries = precacheEntries(build)
  expect(entries.filter((e) => /docx-preview|jszip/.test(e))).toEqual([])
  expect(entries).toContain('/assets/AppsPage-def456.js')
})

test('leaves out every chunk the Word preview loads: its library and both copies of the archive reader', () => {
  const wordChunks = ['assets/docx-preview-pqr678.js', 'assets/jszip.min-stu901.js', 'assets/jszip.min-vwx234.js']
  for (const chunk of wordChunks) {
    expect(precacheEntries(build)).not.toContain(`/${chunk}`)
  }
  expect(precacheEntries(build)).toEqual(precacheEntries(build.filter((f) => !wordChunks.includes(f))))
})

test('leaves out the PDF renderer and its worker', () => {
  const entries = precacheEntries(build)
  expect(entries).not.toContain('/assets/pdf-abc456.js')
  expect(entries).not.toContain('/assets/pdf.worker.min-def789.mjs')
})

test('leaves out the worker itself, source maps, the vendored live view and the licence notices', () => {
  const entries = precacheEntries(build)
  expect(entries).not.toContain('/sw.js')
  expect(entries.some((e) => e.endsWith('.map'))).toBe(false)
  expect(entries.some((e) => e.startsWith('/vendor/'))).toBe(false)
  expect(entries.some((e) => e.endsWith('THIRD_PARTY_NOTICES.txt'))).toBe(false)
})

test('a build without the page is an error', () => {
  expect(() => precacheEntries(['assets/a.js'])).toThrow(/index\.html/)
})

test('fills the template in, and refuses one without its markers', () => {
  const out = renderServiceWorker(template, ['/index.html'], 'v1')
  expect(out).toContain('const VERSION = "v1"')
  expect(out).toContain('"/index.html"')
  expect(() => renderServiceWorker('nothing', [], 'v')).toThrow(/lacks/)
})

test('the plugin writes sw.js from the built files, and its version follows their content', () => {
  const dir = mkdtempSync(join(tmpdir(), 'taskto-pwa-'))
  const write = (name: string, body: string) => {
    mkdirSync(join(dir, name, '..'), { recursive: true })
    writeFileSync(join(dir, name), body)
  }
  const tmpl = join(dir, 'template.js')
  writeFileSync(tmpl, template)
  const out = join(dir, 'dist')
  const run = () => {
    const plugin = pwa(tmpl)
    ;(plugin.configResolved as (c: unknown) => void)({ root: dir, build: { outDir: 'dist' } })
    const close = plugin.closeBundle as { handler: () => void }
    close.handler()
    return readFileSync(join(out, 'sw.js'), 'utf8')
  }
  mkdirSync(out)
  const outWrite = (name: string, body: string) => write(join('dist', name), body)
  outWrite('index.html', '<html>')
  outWrite('assets/index-aaa.js', '1')
  outWrite('assets/Lazy-bbb.js', '2')
  const first = run()
  expect(first).toContain('/assets/Lazy-bbb.js')
  expect(run()).toBe(first)
  outWrite('index.html', '<html lang="en">')
  expect(run()).not.toBe(first)
})

test('the built page links its stylesheets without blocking the first paint', () => {
  const html = [
    '<link rel="modulepreload" crossorigin href="/assets/a.js">',
    '<link rel="stylesheet" crossorigin href="/assets/a.css">',
    '<link rel="stylesheet" media="print" href="/assets/b.css">',
  ].join('\n')
  const out = deferStylesheets(html)
  expect(out).toContain(`${DEFERRED_STYLESHEET} crossorigin href="/assets/a.css">`)
  expect(out.match(/media=/g)).toHaveLength(2)
  expect(deferStylesheets(out)).toBe(out)
  const settled = DEFERRED_STYLESHEET.match(/on(load|error)="this\.dataset\.settled=1"/g)
  expect(settled).toHaveLength(2)
  expect(out).toContain('<link rel="modulepreload" crossorigin href="/assets/a.js">')
})

test("the plugin defers the built page's stylesheets before it takes the version", () => {
  const dir = mkdtempSync(join(tmpdir(), 'taskto-pwa-'))
  const out = join(dir, 'dist')
  mkdirSync(out)
  writeFileSync(join(dir, 'template.js'), template)
  writeFileSync(join(out, 'index.html'), '<link rel="stylesheet" href="/assets/a.css">')
  const plugin = pwa(join(dir, 'template.js'))
  ;(plugin.configResolved as (c: unknown) => void)({ root: dir, build: { outDir: 'dist' } })
  ;(plugin.closeBundle as { handler: () => void }).handler()
  expect(readFileSync(join(out, 'index.html'), 'utf8')).toContain('media="print"')
})
