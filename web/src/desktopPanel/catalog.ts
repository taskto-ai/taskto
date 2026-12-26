import commonMessages from '../i18n/locales/en/common.json'
import uiMessages from '../i18n/locales/en/ui.json'
import { type Catalog, merge, mergeCatalogs } from '../i18n/merge'
import panelMessages from './locales/en'

export const en = merge(commonMessages, uiMessages, panelMessages)

type Loader = () => Promise<Catalog>

const own = import.meta.glob<Catalog>(['./locales/*/index.ts', '!./locales/en/index.ts'], { import: 'default' })
const shared = import.meta.glob<Catalog>(['../i18n/locales/*/{common,ui}.json', '!../i18n/locales/en/*.json'], {
  import: 'default',
})

export const languages: Record<string, Loader> = Object.fromEntries(
  Object.entries(own).map(([path, load]) => {
    const tag = path.split('/')[2]
    const parts = Object.entries(shared)
      .filter(([file]) => file.split('/')[3] === tag)
      .map(([, part]) => part)
    return [path, async () => mergeCatalogs(await Promise.all([load, ...parts].map((part) => part())))]
  }),
)
