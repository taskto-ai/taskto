import { useCallback, useState } from 'react'
import { api, type ConversationMembers, type Member, ws } from '../api'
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
  const [foundAttachments, setFoundAttachments] = useState(false)
  const foundPrivate = useCallback(() => setFoundAttachments(true), [])
  const mine = owner !== undefined
  const everyone = useLoad(
    () => (mine ? api<{ members: Member[] }>(`${ws(workspace)}/members`).then((r) => r.members) : Promise.resolve([])),
    [mine, workspace],
  )
  const availability = useLoad(
    () => (mine ? api<ConversationShareAvailability>(`${url}/share-availability`) : Promise.resolve(undefined)),
    [mine, url],
  )
  const roster = useLoad(
    () => (mine ? api<ConversationMembers>(`${url}/members`).then((r) => r.members ?? []) : Promise.resolve([])),
    [mine, url],
  )
  const left = ids.filter((id) => !shared.includes(id))

  const known = new Map<number, string>()
  for (const m of everyone.data ?? []) known.set(m.id, m.name)
  for (const p of people) known.set(p.id, p.name)
  const names = left.flatMap((id) => known.get(id) ?? [])
  const unnamed = left.length - names.length
  const attached = availability.data?.private_attachments === true || foundAttachments
  const offered = mine && availability.data?.private_attachments === false && !foundAttachments
  const shareable =
    roster.data !== undefined &&
    roster.error === null &&
    !roster.loading &&
    left.some((id) => {
      const member = (everyone.data ?? []).find((m) => m.id === id)
      return (
        member !== undefined && !member.disabled && member.id !== owner && !roster.data?.some((p) => p.user.id === id)
      )
    })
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
            offered && shareable ? (
              <Button size="sm" onClick={() => setSharing(true)}>
                {t('conversations.notNotified.share')}
              </Button>
            ) : undefined
          }
        >
          {names.length === 0
            ? t('conversations.notNotified.unnamed', { count: left.length })
            : unnamed === 0
              ? t('conversations.notNotified.named', { count: left.length, names: format.list(names) })
              : t('conversations.notNotified.namedAndOthers', { count: unnamed, names: format.list(names) })}{' '}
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
          onAttachments={foundPrivate}
          onClose={() => {
            setSharing(false)
            roster.reload()
          }}
        />
      )}
    </>
  )
}
