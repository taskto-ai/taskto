import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { api } from '../api'
import type { AvailableSkill, AvailableSkills } from '../api.gen'
import { useT } from '../i18n'
import { sameLogin } from '../session'
import { matchesSkill } from '../skillSearch'
import { type ActiveMention, currentConversation, type MentionItem } from './mentionSearch'

function activeSkill(text: string, caret: number | null): ActiveMention | null {
  if (caret === null || (caret < text.length && !/\s/.test(text[caret]))) return null
  const match = /(?:^|\s)\/([\p{L}\p{M}\p{N}-]{0,60})$/u.exec(text.slice(0, caret))
  return match ? { start: caret - match[1].length - 1, end: caret, query: match[1] } : null
}

type Loaded = { key: string; same: () => boolean; skills: AvailableSkill[]; failed: boolean }

export type SkillContext = { agent?: number; conversation?: number } | null

export function useSkillPicker(
  workspace: number,
  base: string,
  text: string,
  caret: number | null,
  context?: SkillContext,
) {
  const t = useT()
  const active = useMemo(() => activeSkill(text, caret), [text, caret])
  const id = context?.conversation ?? currentConversation(base)
  const query = id ? `?conversation=${id}` : context?.agent ? `?agent=${context.agent}` : ''
  const url = `/api/me/workspaces/${workspace}/skills/available${query}`
  const [loaded, setLoaded] = useState<Loaded | null>(null)
  const [attempt, setAttempt] = useState(0)
  const [seen, setSeen] = useState(active?.query)
  if (active?.query !== seen) {
    setSeen(active?.query)
    if (active && loaded?.failed) setAttempt((n) => n + 1)
  }
  const key = context !== null && active && `${url}\n${base}\n${attempt}`
  useEffect(() => {
    setLoaded(null)
    if (!key) return
    const same = sameLogin()
    const controller = new AbortController()
    const { signal } = controller
    const publish = (skills: AvailableSkill[], failed: boolean) => {
      if (!signal.aborted && same()) setLoaded({ key, same, skills, failed })
    }
    api<AvailableSkills>(url, { signal }).then(
      ({ skills }) => publish(skills, false),
      () => publish([], true),
    )
    return () => controller.abort()
  }, [key, url])

  const latest = loaded?.key === key && loaded.same() ? loaded : null
  const items: MentionItem[] = []
  if (active && latest) {
    for (const skill of latest.skills) {
      if (!matchesSkill(active.query, skill.name, skill.title, skill.description)) continue
      const scope =
        skill.space_id !== undefined
          ? t(skill.scope === 'folder' ? 'conversations.composer.skillFolder' : 'conversations.composer.skillSpace', {
              id: skill.space_id,
            })
          : t(skill.scope === 'workspace' ? 'settings.skills.workspace.title' : 'settings.skills.mine.title')
      items.push({
        kind: 'skill',
        key: String(skill.id),
        label: `/${skill.name} — ${skill.title}`,
        detail: `${scope} — ${skill.description}`,
        token: t('conversations.composer.useSkill', { name: skill.name }),
      })
    }
  }

  const checking = useRef<AbortController | null>(null)
  useLayoutEffect(() => {
    if (!key || !active) return
    return () => checking.current?.abort()
  }, [key, active])
  const verify = async (item: MentionItem) => {
    if (!latest?.same()) return
    const selected = latest.skills.find((s) => String(s.id) === item.key)
    if (!selected) return
    checking.current?.abort()
    const controller = new AbortController()
    checking.current = controller
    const result = await api<AvailableSkills>(url, { signal: controller.signal }).catch(() => null)
    if (controller.signal.aborted || !latest.same()) return
    return !!result?.skills.some((s) => s.id === selected.id && s.name === selected.name)
  }
  const bare = active !== null && latest !== null && active.query === ''
  const failed = bare && latest.failed
  const none = bare && !latest.failed && latest.skills.length === 0
  return { active, items, verify, none, failed }
}
