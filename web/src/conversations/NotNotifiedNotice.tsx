import { useState } from 'react'
import { api, type Member, ws } from '../api'
import type { ConversationShareAvailability } from '../api.gen'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import type { MentionPerson } from '../mentions'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import { ShareDialog } from './ShareDialog'

export function NotNotifiedNotice({
  workspace,
  url,
  ids,
  people,
  owner,
}: {
  workspace: number
  url: string
  ids: number[]
  people: MentionPerson[]
  owner?: number
}) {
  const t = useT()
  const format = useFormat()
  const [shared, setShared] = useState<number[]>([])
  const [sharing, setSharing] = useState(false)
  const mine = owner !== undefined
  const everyone = useLoad(
    () => (mine ? api<{ members: Member[] }>(`${ws(workspace)}/members`).then((r) => r.members) : Promise.resolve([])),
    [mine, workspace],
  )
  const availability = useLoad(
    () => (mine ? api<ConversationShareAvailability>(`${url}/share-availability`) : Promise.resolve(undefined)),
    [mine, url],
  )
  const left = ids.filter((id) => !shared.includes(id))

  const known = new Map<number, string>()
  for (const m of everyone.data ?? []) known.set(m.id, m.name)
  for (const p of people) known.set(p.id, p.name)
  const names = left.map((id) => known.get(id))
  const named = names.every((name): name is string => name !== undefined)
  const attached = availability.data?.private_attachments === true
  const offered = mine && availability.data?.private_attachments === false
  const help = !mine
    ? 'conversations.notNotified.helpParticipant'
    : attached
      ? 'conversations.notNotified.helpAttachments'
      : 'conversations.notNotified.helpOwner'

  return (
    <>
      {left.length > 0 && (
        <Notice
          tone="warning"
          action={
            offered && named ? (
              <Button size="sm" onClick={() => setSharing(true)}>
                {t('conversations.notNotified.share')}
              </Button>
            ) : undefined
          }
        >
          {named
            ? t('conversations.notNotified.named', { count: left.length, names: format.list(names) })
            : t('conversations.notNotified.unnamed', { count: left.length })}{' '}
          {t(help)}
        </Notice>
      )}
      {sharing && owner !== undefined && (
        <ShareDialog
          workspace={workspace}
          url={url}
          owner={owner}
          open
          suggested={ids}
          onShared={(done) => setShared((all) => [...all, ...done])}
          onClose={() => setSharing(false)}
        />
      )}
    </>
  )
}
