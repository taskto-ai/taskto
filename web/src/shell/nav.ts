import type { Key } from '../i18n'
import type { Section } from '../router'
import type { IconName } from '../ui/Icon'

export type NavSection = Exclude<Section, 'files' | 'notifications' | 'settings' | 'admin' | 'server'>

export const NAV: { section: NavSection; label: Key; icon: IconName }[] = [
  { section: 'home', label: 'shell.sections.home', icon: 'home' },
  { section: 'conversations', label: 'shell.sections.conversations', icon: 'conversations' },
  { section: 'boards', label: 'shell.sections.boards', icon: 'boards' },
  { section: 'apps', label: 'shell.sections.apps', icon: 'apps' },
  { section: 'knowledge', label: 'shell.sections.knowledge', icon: 'knowledge' },
]

export const navSection = (section: Section): Section => (section === 'files' ? 'knowledge' : section)

export const SECTION_LABEL: Record<Section, Key> = {
  home: 'shell.sections.home',
  conversations: 'shell.sections.conversations',
  knowledge: 'shell.sections.knowledge',
  boards: 'shell.sections.boards',
  apps: 'shell.sections.apps',
  files: 'files.mine.title',
  settings: 'shell.sections.settings',
  admin: 'shell.sections.admin',
  server: 'shell.sections.server',
  notifications: 'notifications.title',
}

export const SECTION_ICON: Record<Section, IconName> = {
  ...Object.fromEntries(NAV.map((n) => [n.section, n.icon])),
  files: 'folder',
  settings: 'settings',
  admin: 'shield',
  server: 'server',
  notifications: 'bell',
} as Record<Section, IconName>

export const BRAND = 'taskto.ai'

export const SIDEBAR_ID = 'ui-shell-sidebar'
export const MAIN_ID = 'ui-shell-main'
