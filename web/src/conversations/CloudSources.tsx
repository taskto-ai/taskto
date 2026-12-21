import { api } from '../api'
import type { ConversationFileReads } from '../api.gen'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Dialog } from '../ui/Dialog'
import { Notice } from '../ui/Notice'
import { Row, Rows } from '../ui/Rows'
import { Skeleton } from '../ui/Skeleton'

export function CloudSourcesDialog({ url, open, onClose }: { url: string; open: boolean; onClose: () => void }) {
  const t = useT()
  const format = useFormat()
  const loaded = useLoad(() => api<ConversationFileReads>(`${url}/file-reads`).then((r) => r.reads ?? []), [url])
  const reads = loaded.data
  return (
    <Dialog
      open={open}
      onClose={onClose}
      title={t('conversations.cloudSources.title')}
      description={t('conversations.cloudSources.description')}
    >
      {loaded.error ? (
        <Notice tone="danger">{loaded.error}</Notice>
      ) : !reads ? (
        <Skeleton width="16rem" />
      ) : reads.length === 0 ? (
        <p>{t('conversations.cloudSources.empty')}</p>
      ) : (
        <Rows label={t('conversations.cloudSources.label')}>
          {reads.map((read) => (
            <Row
              key={read.ref}
              title={<bdi>{read.source}</bdi>}
              detail={
                <>
                  <code dir="ltr">{read.ref}</code>{' '}
                  <span>
                    {read.modified_at
                      ? t('conversations.cloudSources.modified', { when: format.dateTime(read.modified_at) })
                      : t('conversations.cloudSources.modifiedUnknown')}
                  </span>{' '}
                  <span>{t('conversations.cloudSources.retrieved', { when: format.dateTime(read.retrieved_at) })}</span>
                </>
              }
            />
          ))}
        </Rows>
      )}
    </Dialog>
  )
}
