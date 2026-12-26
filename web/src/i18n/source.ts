import en from './locales/en'
import type { Catalog } from './merge'

export { en }

export const languages = import.meta.glob<Catalog>(['./locales/*/index.ts', '!./locales/en/index.ts'], {
  import: 'default',
})
