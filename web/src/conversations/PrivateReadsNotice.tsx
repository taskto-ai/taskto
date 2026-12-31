import type { ConversationShareAvailability } from '../api.gen'
import { useT } from '../i18n'
import { Notice } from '../ui/Notice'

export type PrivateReads = Pick<ConversationShareAvailability, 'private_reads' | 'private_reads_causes'>

export function PrivateReadsNotice({ reads }: { reads: PrivateReads }) {
  const t = useT()
  if (reads.private_reads === 'none') return null
  if (reads.private_reads === 'read') return <Notice tone="warning">{t('conversations.share.privateRead')}</Notice>
  const files = reads.private_reads_causes.includes('files_sent')
  const unrecorded = reads.private_reads_causes.includes('unrecorded')
  return (
    <Notice tone="info">
      {files && <p>{t('conversations.share.privateFilesSent')}</p>}
      {unrecorded && <p>{t('conversations.share.privateUnrecorded')}</p>}
      <p>{t('conversations.share.privatePossible')}</p>
    </Notice>
  )
}
