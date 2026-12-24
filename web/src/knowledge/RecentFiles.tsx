import { useId } from 'react'
import { api, type Doc, ws } from '../api'
import type { RecentDocumentList } from '../api.gen'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Button } from '../ui/Button'
import { Heading } from '../ui/Heading'
import { Icon } from '../ui/Icon'
import { Notice } from '../ui/Notice'
import { Skeleton } from '../ui/Skeleton'
import { docIcon, docLabel } from './docs'
import { useLoadingStatus } from './loading'
import { readViewed, recentFiles } from './viewed'

export function RecentFiles({
  workspace,
  space,
  docs,
  onOpen,
}: {
  workspace: number
  space: number
  docs: Doc[]
  onOpen: (path: string) => void
}) {
  const t = useT()
  const format = useFormat()
  const title = useId()
  const recent = useLoad(
    () => api<RecentDocumentList>(`${ws(workspace)}/spaces/${space}/recent-documents`),
    [workspace, space, docs],
  )
  useLoadingStatus(!!recent.loading && !recent.data)
  const files =
    recent.data || recent.error ? recentFiles(recent.data?.docs ?? [], readViewed(workspace, space), docs) : null
  return (
    <div className="kb-landing">
      <section aria-labelledby={title}>
        <Heading level={2} size="section" id={title}>
          {t('knowledge.landing.recentFiles')}
        </Heading>
        {recent.error && (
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
        )}
        {!files ? (
          <div className="kb-landing-loading">
            <Skeleton />
            <Skeleton />
            <Skeleton />
          </div>
        ) : files.length > 0 ? (
          <ul className="kb-recent-list">
            {files.map((file) => (
              <li key={file.path}>
                <Button variant="ghost" className="kb-recent-item" onClick={() => onOpen(file.path)}>
                  <Icon name={docIcon(file.path)} size={18} />
                  <span className="kb-recent-path">{docLabel(file.path)}</span>
                  <time dateTime={file.time}>
                    {t(`knowledge.landing.${file.kind}`, { time: format.dateTime(file.time) })}
                  </time>
                </Button>
              </li>
            ))}
          </ul>
        ) : (
          !recent.error && <p className="kb-landing-empty">{t('knowledge.landing.noRecentFiles')}</p>
        )}
      </section>
    </div>
  )
}
