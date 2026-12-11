import type { Catalog } from '../../merge'
import { mergeModules } from '../../merge'

export default mergeModules(import.meta.glob<Catalog>('./**/*.json', { eager: true, import: 'default' }))
