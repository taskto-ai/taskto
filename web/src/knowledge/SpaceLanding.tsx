import { useId, useRef } from 'react'
import { api } from '../api'
import type { DocumentPinList, RecentDocumentList } from '../api.gen'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Link, routePath } from '../router'
import { Button } from '../ui/Button'
import { Heading } from '../ui/Heading'
import { Icon } from '../ui/Icon'
import { Notice } from '../ui/Notice'
import { PageHeader } from '../ui/PageHeader'
import { Skeleton } from '../ui/Skeleton'
import { docIcon, docLabel } from './docs'
import { useLoadingStatus } from './loading'

export function SpaceLanding({
  base,
  workspace,
  name,
  onOpen,
  onBrowse,
}: {
  base: string
  workspace: number
  name: string
  onOpen: (path: string) => void
  onBrowse: () => void
}) {
  const t = useT()
  const title = useRef<HTMLHeadingElement>(null)
  const pinnedTitle = useId()
  const recentTitle = useId()
  const format = useFormat()
  const pins = useLoad(() => api<DocumentPinList>(`${base}/document-pins`), [base])
  const recent = useLoad(() => api<RecentDocumentList>(`${base}/recent-documents`), [base])
  useLoadingStatus(!!recent.loading && !recent.data)
  return (
    <div className="kb-landing">
      <PageHeader
        title={name}
        titleRef={title}
        path={<Link href={routePath({ workspace, section: 'knowledge' })}>{t('files.library')}</Link>}
        help={t('knowledge.landing.description')}
        actions={<Button onClick={onBrowse}>{t('knowledge.landing.browse')}</Button>}
      />
      <section aria-labelledby={pinnedTitle}>
        <Heading level={2} size="section" id={pinnedTitle}>
          {t('knowledge.landing.pinned')}
        </Heading>
        {pins.error ? (
          <Notice
            tone="danger"
            title={t('knowledge.landing.pinError')}
            action={
              <Button size="sm" onClick={pins.reload}>
                {t('app.tryAgain')}
              </Button>
            }
          >
            {pins.error}
          </Notice>
        ) : !pins.data ? (
          <div className="kb-landing-loading">
            <Skeleton />
          </div>
        ) : pins.data.docs.length === 0 ? (
          <p className="kb-landing-empty">{t('knowledge.landing.noPins')}</p>
        ) : (
          <ul className="kb-recent-list">
            {pins.data.docs.map((doc) => (
              <li key={doc.path}>
                <Button variant="ghost" className="kb-recent-item" onClick={() => onOpen(doc.path)}>
                  <Icon name={docIcon(doc.path)} size={18} />
                  <span className="kb-recent-path">{docLabel(doc.path)}</span>
                </Button>
              </li>
            ))}
          </ul>
        )}
      </section>
      <section aria-labelledby={recentTitle}>
        <Heading level={2} size="section" id={recentTitle}>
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
                  <Icon name={docIcon(doc.path)} size={18} />
                  <span className="kb-recent-path">{docLabel(doc.path)}</span>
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
