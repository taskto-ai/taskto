// @vitest-environment jsdom

import { mkdtempSync, readdirSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, relative, resolve } from 'node:path'
import { build, type Plugin } from 'vite'
import { afterAll, beforeAll, expect, test } from 'vitest'
import { panelCatalog } from '../../vite.panel.config'

const web = resolve(__dirname, '../..')
let out = ''
let names: string[] = []

function inline(html: string): string[] {
  const page = new DOMParser().parseFromString(html, 'text/html')
  return [...page.querySelectorAll('*')].flatMap((element) => {
    const name = element.localName
    const attributes = element.getAttributeNames().filter((attribute) => /^(?:style$|on)/i.test(attribute))
    const content = name === 'style' || (name === 'script' && element.textContent !== '')
    return [...(content ? [name] : []), ...attributes.map((attribute) => `${name} ${attribute}`)]
  })
}

const read = (name: string) => readFileSync(join(out, name), 'utf8')

beforeAll(async () => {
  out = mkdtempSync(join(tmpdir(), 'desktop-panel-'))
  await build({
    configFile: join(web, 'vite.panel.config.ts'),
    logLevel: 'error',
    mode: 'production',
    build: { outDir: out },
  })
  names = readdirSync(out, { recursive: true, encoding: 'utf8' })
})
afterAll(() => rmSync(out, { recursive: true, force: true }))

test('the built page keeps the strict policy and has nothing inline', () => {
  const page = read('index.html')
  expect(page).toContain(
    `<meta http-equiv="Content-Security-Policy" content="default-src 'self'; style-src 'self'; script-src 'self'" />`,
  )
  expect(inline(page)).toEqual([])
})

test.each([
  ['<SCRIPT>alert(1)</SCRIPT >', 'script'],
  ['<script type="module">\n</script>', 'script'],
  ['<STYLE></STYLE>', 'style'],
  ['<div\nSTYLE = "color: red"></div>', 'div style'],
  ['<img/ONERROR=alert(1)>', 'img onerror'],
])('%s put in the built page is found', (html, found) => {
  expect(inline(read('index.html').replace('</body>', `${html}</body>`))).toEqual([found])
})

test('the panel talks to the app only: no API route, request or service worker is in it', () => {
  const scripts = names.filter((name) => name.endsWith('.js'))
  expect(scripts.length).toBeGreaterThan(0)
  for (const name of scripts) {
    expect(read(name), name).not.toMatch(
      /\bfetch\(|XMLHttpRequest|EventSource|WebSocket|sendBeacon|serviceWorker|\/api\//,
    )
  }
  expect(scripts.some((name) => read(name).includes('/wails/runtime.js'))).toBe(true)
})

test('it holds its own messages and none of the web app’s areas', () => {
  const text = names
    .filter((name) => name.endsWith('.js'))
    .map(read)
    .join('\n')
  expect(text).toContain('Move this computer to the app?')
  expect(text).toContain('Mover este computador para o app?')
  expect(text).not.toContain('Review the launch checklist')
  const settings = JSON.parse(readFileSync(join(web, 'src/i18n/locales/en/settings/server.json'), 'utf8'))
  expect(text).not.toContain(settings.settings.server.title)
  expect(names.some((name) => name.endsWith('THIRD_PARTY_NOTICES.txt'))).toBe(true)
})

test.each(['C:/taskto/web/src', '/home/me/taskto/web/src'])(
  'the panel’s messages replace the web app’s in %s',
  (src) => {
    const { resolveId } = panelCatalog()
    if (typeof resolveId !== 'function') throw new Error('resolveId is not a function')
    const resolved = (source: string, importer: string) => Reflect.apply(resolveId, {}, [source, importer, {}])
    expect(resolved('./source', `${src}/i18n/index.tsx`)).toBe(`${src}/desktopPanel/catalog.ts`)
    expect(resolved('./source', `${src}/other/index.tsx`)).toBeUndefined()
    expect(resolved('./merge', `${src}/i18n/index.tsx`)).toBeUndefined()
  },
)

test('a build without the panel’s messages fails', async () => {
  const webAppMessages: Plugin = {
    name: 'web-app-messages',
    enforce: 'pre',
    resolveId: {
      order: 'pre',
      handler: (source, importer) =>
        source === './source' && importer?.endsWith('/i18n/index.tsx') ? join(web, 'src/i18n/source.ts') : null,
    },
  }
  await expect(
    build({
      configFile: join(web, 'vite.panel.config.ts'),
      logLevel: 'silent',
      mode: 'production',
      plugins: [webAppMessages],
      build: { write: false },
    }),
  ).rejects.toThrow('own messages are not in the build')
})

test('no module of the web app imports the panel, so the server never ships it', () => {
  const src = join(web, 'src')
  const modules = readdirSync(src, { recursive: true, encoding: 'utf8' }).filter(
    (name) =>
      /\.tsx?$/.test(name) &&
      !/\.test\.tsx?$/.test(name) &&
      !name.startsWith('desktopPanel') &&
      !name.startsWith('test'),
  )
  const importing = modules.filter((name) => /['"][^'"\n]*desktopPanel/.test(readFileSync(join(src, name), 'utf8')))
  expect(importing.map((name) => relative(src, join(src, name)))).toEqual([])
  expect(readFileSync(join(web, 'vite.config.ts'), 'utf8')).not.toContain('desktop')
})
