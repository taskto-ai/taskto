import { ws } from '../api'
import { navigate, routePath } from '../router'
import { onSessionChange, sameLogin } from '../session'

let pending: { base: string; path: string; text: string; mine: () => boolean } | null = null
onSessionChange(() => {
  pending = null
})

export function citeInConversation(workspace: number, id: number, text: string) {
  const path = routePath({ workspace, section: 'conversations', item: String(id) })
  const entry = { base: `${ws(workspace)}/conversations/${id}`, path, text, mine: sameLogin() }
  navigate(path, {
    onCommit: () => {
      pending = entry
      setTimeout(() => {
        if (pending === entry) pending = null
      }, 30000)
    },
  })
}

export function takeCitation(base: string, path: string) {
  if (!pending || pending.base !== base || pending.path !== path || !pending.mine()) return
  const { text } = pending
  pending = null
  return text
}
