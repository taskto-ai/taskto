import { api, type SkillScope } from './api'
import type { AvailableSkills } from './api.gen'
import type { T } from './i18n'
import { ICON_NAMES } from './ui/Icon'

export type AgentChoice = {
  id: number
  name: string
  title: string
  icon: string
  description: string
  scope: SkillScope
  space_id?: number
  space_name?: string
}

export type Guidance = {
  instructions: string
  skills_mode: 'all' | 'selected'
  skill_ids: number[]
}

export type AgentProfile = AgentChoice & Guidance & { enabled: boolean }

export function agentIcon(icon: string) {
  return ICON_NAMES.find((name) => name === icon) ?? 'conversations'
}

export function agentScope(t: T, scope: string, name?: string) {
  if (scope === 'space') return name ? t('settings.agents.teamName', { name }) : t('settings.agents.team')
  return t(scope === 'user' ? 'settings.agents.personal' : 'settings.agents.company')
}

export async function availableSkills(workspace: number) {
  const { skills } = await api<AvailableSkills>(`/api/me/workspaces/${workspace}/skills/available`)
  return skills.filter((skill) => skill.scope === 'user' || skill.scope === 'space' || skill.scope === 'workspace')
}
