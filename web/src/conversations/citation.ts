import { ws } from '../api'
import { type Place, routePath } from '../router'
import { onSessionChange, sameLogin } from '../session'

export type Citation = { text: string } | { file: { path: string; version: string } }

let pending: { base: string; path: string; citation: Citation; mine: () => boolean } | null = null
onSessionChange(() => {
  pending = null
})

export function citeInConversation(go: Place['navigate'], workspace: number, id: number, citation: Citation) {
  const path = routePath({ workspace, section: 'conversations', item: String(id) })
  const entry = { base: `${ws(workspace)}/conversations/${id}`, path, citation, mine: sameLogin() }
  go(path, {
    onCommit: () => {
      pending = entry
      setTimeout(() => {
        if (pending === entry) pending = null
      }, 30000)
    },
  })
}

export function takeCitation(base: string, path: string, canAttach: boolean) {
  if (!pending || pending.base !== base || pending.path !== path || !pending.mine()) return
  if ('file' in pending.citation && !canAttach) return
  const { citation } = pending
  pending = null
  return citation
}
