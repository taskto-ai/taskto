import { useEffect, useState } from 'react'
import { api, type Space, ws } from '../api'
import type { RecentDocumentList } from '../api.gen'
import { documentTitle } from '../knowledge/docs'
import { sameLogin } from '../session'
import { spaceLabel } from '../spaces'
import { documentToken, type MentionItem } from './mentionSearch'

const SPACES = 6
const SHOWN = 5

type Recent = { space: Space; path: string; time: string }
type Loaded = { workspace: number; same: () => boolean; files: Recent[] }

async function recentIn(workspace: number, space: Space, signal: AbortSignal): Promise<Recent[]> {
  try {
    const { docs } = await api<RecentDocumentList>(`${ws(workspace)}/spaces/${space.id}/recent-documents`, { signal })
    return docs.map((d) => ({ space, path: d.path, time: d.time }))
  } catch {
    return []
  }
}

export function useRecentFiles(workspace: number, enabled: boolean): MentionItem[] {
  const [loaded, setLoaded] = useState<Loaded | null>(null)
  useEffect(() => {
    setLoaded(null)
    if (!enabled) return
    const same = sameLogin()
    const controller = new AbortController()
    const { signal } = controller
    api<{ spaces: Space[] }>(`${ws(workspace)}/spaces`, { signal })
      .then(async ({ spaces }) => {
        const readable = spaces.filter((s) => !s.archived_at && s.access !== 'none')
        const open = [
          ...readable.filter((s) => s.kind === 'private'),
          ...readable.filter((s) => s.kind !== 'private').slice(0, SPACES),
        ]
        const lists = await Promise.all(open.map((s) => recentIn(workspace, s, signal)))
        const files = lists
          .flat()
          .sort((a, b) => b.time.localeCompare(a.time))
          .slice(0, SHOWN)
        if (!signal.aborted && same()) setLoaded({ workspace, same, files })
      })
      .catch(() => {
        if (!signal.aborted && same()) setLoaded({ workspace, same, files: [] })
      })
    return () => controller.abort()
  }, [enabled, workspace])
  if (!enabled || loaded?.workspace !== workspace || !loaded.same()) return []
  return loaded.files.map((f) => ({
    kind: 'document',
    key: `document:${f.space.id}:${f.path}`,
    label: documentTitle({ path: f.path }),
    detail: `${spaceLabel(f.space)} / ${f.path}`,
    token: documentToken(workspace, { space_id: f.space.id, path: f.path, title: '' }),
  }))
}
