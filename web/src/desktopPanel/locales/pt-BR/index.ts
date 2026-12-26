import type { Catalog } from '../../../i18n/merge'
import { mergeModules } from '../../../i18n/merge'

export default mergeModules(import.meta.glob<Catalog>('./**/*.json', { eager: true, import: 'default' }))
