import { join } from 'node:path'
import react from '@vitejs/plugin-react'
import { defineConfig, type Plugin } from 'vite'
import { fontNotices } from './pwa/notices.ts'

const WORDS = '/src/i18n/index.tsx'
const CATALOG = '/src/desktopPanel/catalog.ts'

export function panelCatalog(): Plugin {
  return {
    name: 'taskto-panel-catalog',
    enforce: 'pre',
    resolveId(source, importer) {
      if (source === './source' && importer?.endsWith(WORDS)) return importer.slice(0, -WORDS.length) + CATALOG
    },
    generateBundle() {
      const words = [...this.getModuleIds()].find((id) => id.endsWith(WORDS))
      if (!words || !this.getModuleInfo(words)?.importedIds.some((id) => id.endsWith(CATALOG)))
        this.error("the panel's own messages are not in the build, so it would show their keys")
    },
  }
}

export default defineConfig({
  root: join(import.meta.dirname, 'desktop-panel'),
  base: './',
  publicDir: false,
  plugins: [panelCatalog(), react(), fontNotices(import.meta.dirname)],
  build: {
    outDir: join(import.meta.dirname, '../desktop/panel/dist'),
    emptyOutDir: false,
    assetsInlineLimit: 0,
    modulePreload: { polyfill: false },
  },
})
