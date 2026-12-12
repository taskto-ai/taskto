import { type Dispatch, type SetStateAction, useCallback, useEffect, useRef, useState } from 'react'
import { api, errorText, ws } from '../api'

export type Filter = 'requested' | 'approved' | 'rejected' | 'revoked'
export const FILTERS: Filter[] = ['requested', 'approved', 'rejected', 'revoked']

export type Resource = 'integration-approvals' | 'data-source-approvals'

export type Seeded<T> = { ok: true; value: T } | { ok: false; error: string }
export type Seed<T> = { readonly result: Seeded<T> }

export async function readFirstPage<T>(workspace: number, resource: Resource): Promise<Seeded<T>> {
  try {
    return { ok: true, value: await api<T>(`${ws(workspace)}/${resource}?status=requested`) }
  } catch (e) {
    return { ok: false, error: errorText(e) }
  }
}

export type ApprovalList<T> = {
  list: T | null
  setList: Dispatch<SetStateAction<T | null>>
  error: string | null
  setError: Dispatch<SetStateAction<string | null>>
  latest: { readonly current: number }
  reread: () => void
}

export function useApprovalList<T>(
  workspace: number,
  resource: Resource,
  filter: Filter,
  seed: Seed<T> | null,
  waiting: boolean,
): ApprovalList<T> {
  const [list, setList] = useState<T | null>(null)
  const [error, setError] = useState<string | null>(null)
  const latest = useRef(0)
  const applied = useRef<Seed<T> | null>(null)
  const lastRun = useRef<unknown[] | null>(null)

  const read = useCallback(
    (workspace: number, filter: Filter) => {
      const mine = ++latest.current
      setList(null)
      setError(null)
      api<T>(`${ws(workspace)}/${resource}?status=${filter}`)
        .then((r) => latest.current === mine && setList(r))
        .catch((e: unknown) => latest.current === mine && setError(errorText(e)))
    },
    [resource],
  )

  const [expired, setExpired] = useState(false)
  const [seenWorkspace, setSeenWorkspace] = useState(workspace)
  const first = filter === 'requested'
  if (seenWorkspace !== workspace) {
    setSeenWorkspace(workspace)
    setExpired(!first)
  } else if (!first && !expired) {
    setExpired(true)
  }
  const gate = first && waiting && !expired
  const usable = first && !expired ? seed : null
  useEffect(() => {
    const run = [read, workspace, filter, gate, usable]
    const previous = lastRun.current
    lastRun.current = run
    if (previous && run.every((v, i) => v === previous[i])) return
    if (gate) {
      latest.current++
      setList(null)
      setError(null)
      return
    }
    if (usable && applied.current !== usable) {
      applied.current = usable
      latest.current++
      setList(usable.result.ok ? usable.result.value : null)
      setError(usable.result.ok ? null : usable.result.error)
      return
    }
    read(workspace, filter)
  }, [read, workspace, filter, gate, usable])

  const reread = useCallback(() => read(workspace, filter), [read, workspace, filter])

  return { list, setList, error, setError, latest, reread }
}
