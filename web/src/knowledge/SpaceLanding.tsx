import { api, type Doc } from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Button } from '../ui/Button'
import { Heading } from '../ui/Heading'
import { Icon } from '../ui/Icon'
import { Notice } from '../ui/Notice'
import { Skeleton } from '../ui/Skeleton'
import { useLoadingStatus } from './loading'

type RecentDoc = Doc & { time: string }

export function SpaceLanding({
  base,
  name,
  onOpen,
  onBrowse,
}: {
  base: string
  name: string
  onOpen: (path: string) => void
  onBrowse: () => void
}) {
  const t = useT()
  const format = useFormat()
  const recent = useLoad(() => api<{ docs: RecentDoc[] }>(`${base}/recent-documents`), [base])
  useLoadingStatus(!!recent.loading && !recent.data)
  return (
    <div className="kb-landing">
      <header className="kb-landing-head">
        <Heading level={2} size="title" data-landing-title tabIndex={-1}>
          {name}
        </Heading>
        <p>{t('knowledge.landing.description')}</p>
        <Button onClick={onBrowse}>{t('knowledge.landing.browse')}</Button>
      </header>
      <section aria-labelledby="kb-recent-title">
        <Heading level={3} size="section" id="kb-recent-title">
          {t('knowledge.landing.recent')}
        </Heading>
        {recent.error ? (
          <Notice
            tone="danger"
            title={t('knowledge.landing.error')}
            action={
              <Button size="sm" onClick={recent.reload}>
                {t('app.tryAgain')}
              </Button>
            }
          >
            {recent.error}
          </Notice>
        ) : !recent.data ? (
          <div className="kb-landing-loading">
            <Skeleton />
            <Skeleton />
            <Skeleton />
          </div>
        ) : recent.data.docs.length === 0 ? (
          <p className="kb-landing-empty">{t('knowledge.landing.empty')}</p>
        ) : (
          <ul className="kb-recent-list">
            {recent.data.docs.map((doc) => (
              <li key={doc.path}>
                <Button variant="ghost" className="kb-recent-item" onClick={() => onOpen(doc.path)}>
                  <Icon name="file" size={18} />
                  <span className="kb-recent-path">{doc.path}</span>
                  <time dateTime={doc.time}>{format.dateTime(doc.time)}</time>
                </Button>
              </li>
            ))}
          </ul>
        )}
      </section>
    </div>
  )
}
