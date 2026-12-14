import { useEffect, useMemo, useRef, useState } from 'react'
import { api, errorText } from '../api'
import type { AgentPrivateMarkList } from '../api.gen'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { Button } from '../ui/Button'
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
  loading?: boolean
  shared: boolean
  reload: () => void
}

const above = (path: string) => {
  const folders: string[] = []
  for (let at = path.indexOf('/'); at !== -1; at = path.indexOf('/', at + 1)) folders.push(path.slice(0, at))
  return folders
}

export function useAgentPrivate(base: string | null, listing: unknown, shared = false): AgentPrivate {
  const marks = useLoad(
    () => (base ? api<AgentPrivateMarkList>(`${base}/agent-private`).then((r) => r.paths) : Promise.resolve([])),
    [base],
  )
  const [failed, setFailed] = useState<{ base: string | null; text: string } | null>(null)
  const { reload } = marks
  const seen = useRef({ base, listing })
  useEffect(() => {
    const before = seen.current
    if (before.base === base && before.listing !== undefined && listing !== undefined && before.listing !== listing)
      reload()
    seen.current = { base, listing }
  }, [base, listing, reload])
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
    loading: marks.loading,
    shared,
    reload,
  }
}

const explanation = (shared: boolean) => (shared ? 'knowledge.private.sharedNote' : 'knowledge.private.note')

export function PrivateLock({ state, shared = false }: { state: PrivateState; shared?: boolean }) {
  const t = useT()
  if (!state) return null
  return (
    <span className="private-lock" title={t(explanation(shared))}>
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
    <MenuItem
      icon="lock"
      disabled={state === 'inherited'}
      description={state === null ? t(explanation(marks.shared)) : undefined}
      onSelect={() => void marks.toggle(path, folder)}
    >
      {state === 'own'
        ? t('knowledge.private.clear')
        : state === 'inherited'
          ? t('knowledge.private.fromFolder')
          : t('knowledge.private.set')}
    </MenuItem>
  )
}

export function PrivateNotes({ marks, personal }: { marks: AgentPrivate; personal?: boolean }) {
  const t = useT()
  return (
    <>
      {personal && <p className="private-note">{t('files.mine.access')}</p>}
      {marks.error && (
        <Notice
          tone="danger"
          action={
            <Button size="sm" onClick={marks.reload}>
              {t('app.tryAgain')}
            </Button>
          }
        >
          {marks.error}
        </Notice>
      )}
    </>
  )
}
