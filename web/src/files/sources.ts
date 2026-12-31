import { useEffect, useState } from 'react'
import { api, type Space, type SpaceIntegration, ws } from '../api'

export function useFileSources(workspace: number, known?: Space[], includeAccounts = false) {
  const [sources, setSources] = useState<SpaceIntegration[] | null>(null)
  const [error, setError] = useState(false)
  useEffect(() => {
    const controller = new AbortController()
    setSources(null)
    setError(false)
    const base = ws(workspace)
    const listed = known
      ? Promise.resolve({ spaces: known })
      : api<{ spaces: Space[] }>(`${base}/spaces`, { signal: controller.signal })
    void listed
      .then(({ spaces }) =>
        Promise.all(
          spaces.map((space) =>
            api<{ integrations: SpaceIntegration[] }>(`${base}/spaces/${space.id}/integrations`, {
              signal: controller.signal,
            }),
          ),
        ),
      )
      .then((lists) => {
        if (controller.signal.aborted) return
        const unique = new Map<number, SpaceIntegration>()
        for (const list of lists)
          for (const source of list.integrations) {
            if (
              (source.kind === 'files' || (includeAccounts && ['gmail', 'calendar'].includes(source.kind))) &&
              source.status === 'active'
            )
              unique.set(source.id, source)
          }
        setSources([...unique.values()])
      })
      .catch(() => {
        if (!controller.signal.aborted) setError(true)
      })
    return () => controller.abort()
  }, [workspace, known, includeAccounts])
  return { sources, error }
}
