import { useEffect, useMemo, useRef, useState } from 'react'
import { api, errorText } from '../api'
import type { AgentPrivateMarkList } from '../api.gen'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { Icon } from '../ui/Icon'
import { MenuItem } from '../ui/Menu'
import { Notice } from '../ui/Notice'
import { encodePath } from './docs'
import './agentPrivate.css'

export type PrivateState = 'own' | 'inherited' | null

export type AgentPrivate = {
  state: (path: string) => PrivateState
  toggle: (path: string, folder: boolean) => Promise<void>
  error: string | null
}

const above = (path: string) => {
  const folders: string[] = []
  for (let at = path.indexOf('/'); at !== -1; at = path.indexOf('/', at + 1)) folders.push(path.slice(0, at))
  return folders
}

export function useAgentPrivate(base: string | null, listing: unknown): AgentPrivate {
  const marks = useLoad(
    () => (base ? api<AgentPrivateMarkList>(`${base}/agent-private`).then((r) => r.paths) : Promise.resolve([])),
    [base],
  )
  const [failed, setFailed] = useState<{ base: string | null; text: string } | null>(null)
  const { reload } = marks
  const seen = useRef(listing)
  useEffect(() => {
    if (seen.current !== listing && seen.current !== undefined) reload()
    seen.current = listing
  }, [listing, reload])
  const paths = useMemo(() => new Set((marks.data ?? []).map((m) => m.path)), [marks.data])
  const state = (path: string): PrivateState =>
    paths.has(path) ? 'own' : above(path).some((p) => paths.has(p)) ? 'inherited' : null
  const toggle = async (path: string, folder: boolean) => {
    if (!base) return
    setFailed(null)
    try {
      if (paths.has(path)) await api(`${base}/agent-private/${encodePath(path)}`, { method: 'DELETE' })
      else await api(`${base}/agent-private`, { method: 'POST', body: { path, folder } })
    } catch (e) {
      setFailed({ base, text: errorText(e) })
    }
    reload()
  }
  const shown = failed?.base === base ? failed.text : null
  return {
    state,
    toggle,
    error: shown ?? marks.error,
  }
}

export function PrivateLock({ state }: { state: PrivateState }) {
  const t = useT()
  if (!state) return null
  return (
    <span className="private-lock" data-state={state}>
      <Icon
        name="lock"
        size={16}
        label={state === 'own' ? t('knowledge.private.lock') : t('knowledge.private.lockInherited')}
      />
    </span>
  )
}

export function PrivateMenuItem({ marks, path, folder }: { marks: AgentPrivate; path: string; folder: boolean }) {
  const t = useT()
  const state = marks.state(path)
  return (
    <MenuItem icon="lock" disabled={state === 'inherited'} onSelect={() => void marks.toggle(path, folder)}>
      {state === 'own'
        ? t('knowledge.private.clear')
        : state === 'inherited'
          ? t('knowledge.private.fromFolder')
          : t('knowledge.private.set')}
    </MenuItem>
  )
}

export function PrivateNotes({ marks }: { marks: AgentPrivate }) {
  const t = useT()
  return (
    <>
      <p className="private-note">{t('knowledge.private.note')}</p>
      {marks.error && <Notice tone="danger">{marks.error}</Notice>}
    </>
  )
}
