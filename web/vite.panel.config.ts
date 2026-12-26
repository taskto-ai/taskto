import { join } from 'node:path'
import react from '@vitejs/plugin-react'
import { defineConfig, type Plugin } from 'vite'
import { fontNotices } from './pwa/notices.ts'

const src = join(import.meta.dirname, 'src')

function panelCatalog(): Plugin {
  return {
    name: 'taskto-panel-catalog',
    enforce: 'pre',
    resolveId(source, importer) {
      if (source === './source' && importer === join(src, 'i18n/index.tsx')) return join(src, 'desktopPanel/catalog.ts')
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
