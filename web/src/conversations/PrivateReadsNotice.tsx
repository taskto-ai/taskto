import { useT } from '../i18n'
import { Notice } from '../ui/Notice'

export function PrivateReadsNotice({ reads }: { reads?: string }) {
  const t = useT()
  if (reads === 'read') return <Notice tone="warning">{t('conversations.share.privateRead')}</Notice>
  if (reads === 'possible') return <Notice tone="warning">{t('conversations.share.privatePossible')}</Notice>
  return null
}
