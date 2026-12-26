import { cpSync, createReadStream, existsSync, readdirSync, readFileSync, statSync } from 'node:fs'
import { createRequire } from 'node:module'
import { dirname, join, normalize, sep } from 'node:path'
import type { Plugin } from 'vite'

const FONT_NAME = /["'`]\.\/(fonts\/[^"'`]+\.woff2)["'`]/g
const LOCALE = /^\.\/locales\/([A-Za-z-]+?)-[A-Z0-9]{8}\.js$/
const KEPT_LOCALES = ['en', 'pt-BR', 'percentages']
export const DEVICE_FONTS = ['Xiaolai', 'Liberation']
const CDN = 'https://esm.sh/'
const SERVICE =
  /https:\/\/(?:(?:json|libraries|oss-ai|oss-collab)\.excalidraw\.com|[\w-]+\.cloudfunctions\.net|[\w-]+\.firebaseio\.com)/g
const PAGE_ORIGIN = '$' + '{window.location.origin}'
const NOWHERE = 'https://off.invalid'
const FOREIGN =
  /https?:\/\/(?:[\w-]+\.)*(?:esm\.sh|esm\.run|jsdelivr\.net|unpkg\.com|cloudfunctions\.net|firebaseio\.com|(?:json|libraries|oss-ai|oss-collab)\.excalidraw\.com)\b/
const NO_MERMAID = '\0taskto-no-mermaid'
const HELPERS = ['browser-fs-access', 'canvas-roundrect-polyfill', 'image-blob-reduce', 'pica', 'roughjs']

export type Package = { root: string; version: string }

export function excalidrawPackage(web: string): Package {
  const entry = createRequire(join(web, 'package.json')).resolve('@excalidraw/excalidraw')
  const root = dirname(dirname(dirname(entry)))
  const { version } = JSON.parse(readFileSync(join(root, 'package.json'), 'utf8')) as { version: string }
  return { root, version }
}

export const assetPath = (version: string) => `/assets/excalidraw-${version}/`

export const isExcalidraw = (id: string) => /[\\/]@excalidraw[\\/]/.test(id)

export const onlyForExcalidraw = (id: string) =>
  isExcalidraw(id) || id === NO_MERMAID || HELPERS.some((name) => id.includes(`/node_modules/${name}/`))

export const withoutHosts = (code: string, base: string) =>
  code.replaceAll(`\`${CDN}`, `\`${PAGE_ORIGIN}${base}`).replace(SERVICE, NOWHERE)

export function withoutDeviceFonts(code: string): string {
  let kept = code
  for (const font of DEVICE_FONTS) {
    const first = new RegExp(`var ([\\w$]+)\\s*=\\s*"\\./fonts/${font}/`).exec(code)?.[1]
    if (!first) continue
    const faces = new RegExp(`var ([\\w$]+)\\s*=\\s*\\[\\s*\\{\\s*uri:\\s*${first.replaceAll('$', '\\$')}\\b`).exec(
      code,
    )?.[1]
    const used = `...${faces}`
    if (!faces || kept.split(used).length !== 2) throw new Error(`${font} is registered in another way than expected`)
    kept = kept.replace(used, () => '')
  }
  return kept
}

const isDeviceFont = (path: string) => DEVICE_FONTS.some((font) => path.startsWith(`fonts/${font}/`))

export function keptLocale(source: string, files: readonly string[]): string | null {
  const locale = LOCALE.exec(source)?.[1]
  if (!locale || KEPT_LOCALES.includes(locale)) return null
  return files.find((f) => /^en-[A-Z0-9]{8}\.js$/.test(f)) ?? null
}

export function problems(code: string, hasFont: (path: string) => boolean): string[] {
  const named = [...code.matchAll(FONT_NAME)].map((m) => m[1])
  const missing = named.filter((path) => !isDeviceFont(path) && !hasFont(path))
  const foreign = FOREIGN.exec(code)?.[0]
  return [
    ...missing.map((path) => `${path} is not in the package`),
    ...(foreign ? [`the bundle names ${foreign}`] : []),
  ]
}

function patches(base: string): Plugin {
  return {
    name: 'taskto-excalidraw-patches',
    enforce: 'pre',
    resolveId(source, importer) {
      if (!importer || !isExcalidraw(importer)) return null
      if (source === '@excalidraw/mermaid-to-excalidraw') return NO_MERMAID
      if (!LOCALE.test(source)) return null
      const locale = keptLocale(source, readdirSync(join(dirname(importer), 'locales')))
      return locale ? this.resolve(`./locales/${locale}`, importer) : null
    },
    load(id) {
      if (id !== NO_MERMAID) return null
      return 'export const parseMermaidToExcalidraw = () => Promise.reject(new Error("diagrams from text are off"))'
    },
    transform(code, id) {
      if (!isExcalidraw(id)) return null
      const patched = withoutDeviceFonts(withoutHosts(code, base))
      return patched === code ? null : { code: patched, map: null }
    },
  }
}

export function excalidraw(web: string): Plugin[] {
  const { root, version } = excalidrawPackage(web)
  const dist = join(root, 'dist/prod')
  const fonts = join(dist, 'fonts')
  const base = assetPath(version)
  let outDir = 'dist'
  const main: Plugin = {
    name: 'taskto-excalidraw',
    config: () => ({
      define: { __EXCALIDRAW_ASSET_PATH__: JSON.stringify(base) },
      optimizeDeps: { include: ['@excalidraw/excalidraw'], rolldownOptions: { plugins: [patches(base)] } },
    }),
    configResolved(config) {
      outDir = join(config.root, config.build.outDir)
    },
    configureServer(server) {
      server.middlewares.use(`${base}fonts`, (req, res, next) => {
        let rel: string
        try {
          rel = normalize(decodeURIComponent((req.url ?? '/').split('?')[0]))
        } catch {
          return next()
        }
        const file = join(fonts, rel)
        if (!file.startsWith(fonts + sep) || !existsSync(file) || !statSync(file).isFile()) return next()
        res.setHeader('Content-Type', 'font/woff2')
        createReadStream(file).pipe(res)
      })
    },
    generateBundle(_options, bundle) {
      for (const out of Object.values(bundle)) {
        if (out.type !== 'chunk' || !out.moduleIds.some(isExcalidraw)) continue
        const found = problems(out.code, (path) => existsSync(join(dist, path)))
        if (found.length) this.error(`Excalidraw would load from outside this server: ${found.join('; ')}`)
      }
    },
    writeBundle() {
      for (const font of readdirSync(fonts).filter((name) => !DEVICE_FONTS.includes(name)))
        cpSync(join(fonts, font), join(outDir, base, 'fonts', font), { recursive: true })
    },
  }
  return [{ ...patches(base), apply: 'build' }, main]
}
