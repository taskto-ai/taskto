import { useEffect } from 'react'
import { api, forAccount, type NodeList } from '../api'
import { type Loaded, useLoad } from '../load'
import { sameLogin, sessionUser } from '../session'

export type Nodes = Loaded<NodeList | null>

const EMPTY: NodeList = { nodes: [], workspaces_off: [] }

export function useNodeList(enabled: boolean): Nodes {
  const nodes = useLoad<NodeList | null>(() => {
    if (!enabled) return Promise.resolve(EMPTY)
    const mine = sameLogin()
    const user = sessionUser()
    return api<NodeList>('/api/me/nodes', user === null ? {} : { headers: forAccount(user) }).then(
      (r) => (mine() ? r : null),
      (e: unknown) => {
        if (mine()) throw e
        return null
      },
    )
  }, [enabled])
  const ignored = nodes.data === null
  const { error, reload, settled } = nodes
  useEffect(() => {
    if (ignored && error === null && settled !== undefined && settled > 0) reload()
  }, [ignored, error, reload, settled])
  return nodes
}
