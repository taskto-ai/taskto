import type { Key, Params } from '../i18n'
import type { Area, Tab } from './areas'

export const GLOSSARY_FILE = 'glossary.md'

export const DICTATION_HELP: Key = 'settings.dictation.intro'

export const cliAccountsHelp = (area: Area): Key =>
  area === 'admin' ? 'settings.help.sharedCliAccounts' : 'settings.help.cliAccounts'

const AFTER_SCOPE_HELP: Partial<Record<Tab, (area: Area) => { key: Key; params?: Params }>> = {
  dictation: () => ({ key: DICTATION_HELP, params: { file: GLOSSARY_FILE } }),
  'cli-accounts': (area) => ({ key: cliAccountsHelp(area) }),
}

export const helpAfterScope = (tab: Tab, area: Area) => AFTER_SCOPE_HELP[tab]?.(area) ?? null
