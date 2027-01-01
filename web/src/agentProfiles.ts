import { api } from './api'
import type { AvailableSkills } from './api.gen'
import type { T } from './i18n'
import { ICON_NAMES } from './ui/Icon'

export function agentIcon(icon: string) {
  return ICON_NAMES.find((name) => name === icon && name !== 'conversations') ?? 'agent'
}

export function agentScope(t: T, scope: string, name?: string) {
  if (scope === 'space') return name ? t('settings.agents.teamName', { name }) : t('settings.agents.team')
  return t(scope === 'user' ? 'settings.agents.personal' : 'settings.agents.company')
}

export async function availableSkills(workspace: number) {
  const { skills } = await api<AvailableSkills>(`/api/me/workspaces/${workspace}/skills/available`)
  return skills.filter((skill) => skill.scope === 'user' || skill.scope === 'space' || skill.scope === 'workspace')
}
