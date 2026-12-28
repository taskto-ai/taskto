import type { Conversation } from '../api'
import { conversationTitle } from '../conversations/title'
import { useT } from '../i18n'
import type { Loaded } from '../load'
import { LinkPicker, matchesWords } from './LinkPicker'

export function matchConversations(mine: Conversation[], linked: string[], query: string): Conversation[] {
  return mine.filter((c) => !linked.includes(String(c.id)) && matchesWords(conversationTitle(c), query))
}

export function ConversationPicker({
  mine,
  linked,
  busy,
  open,
  onOpen,
  onPick,
}: {
  mine: Loaded<Conversation[]>
  linked: string[]
  busy: boolean
  open: boolean
  onOpen: (open: boolean) => void
  onPick: (id: string) => Promise<boolean>
}) {
  const t = useT()
  return (
    <LinkPicker
      words={{
        opener: t('boards.linkConversationOpen'),
        legend: t('boards.linkConversation'),
        find: t('boards.findConversation'),
        placeholder: t('boards.findConversationPlaceholder'),
        empty: t('boards.noConversationsOfYours'),
        noMatch: t('boards.noConversationMatches'),
        matches: (count) => t('boards.conversationMatches', { count }),
      }}
      open={open}
      onOpen={onOpen}
      linked={linked.length > 0}
      busy={busy}
      loaded={mine.data !== undefined}
      isEmpty={mine.data?.length === 0}
      error={mine.error}
      onRetry={mine.reload}
      search={(query) =>
        matchConversations(mine.data ?? [], linked, query).map((c) => {
          const name = conversationTitle(c)
          return {
            id: String(c.id),
            name,
            hint: c.archived_at ? t('boards.archivedConversation') : undefined,
            label: t(c.archived_at ? 'boards.linkArchivedNamed' : 'boards.linkNamed', { name }),
          }
        })
      }
      onPick={onPick}
    />
  )
}
