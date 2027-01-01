import { type ComponentProps, useMemo, useState } from 'react'
import type { App } from '../api'
import { useFormat, useT } from '../i18n'
import { saveDropped } from '../offline/dropped'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { EmptyState } from '../ui/EmptyState'
import { LazyAppView as AppView } from './LazyAppView'
import { httpTransport } from './transport'
import './AppStage.css'
import './Apps.css'

export function AppStage({
  base,
  app,
  reloadKey,
  screen,
  onAction,
  builder,
  onAgentConsentRequired,
}: {
  base: string
  app: App
  reloadKey?: number
  screen?: string
  onAction?: () => void
  builder?: boolean
  onAgentConsentRequired?: () => Promise<boolean>
}) {
  const t = useT()
  const f = useFormat()
  const [wantsDraft, setWantsDraft] = useState(builder ?? false)
  const [queued, setQueued] = useState(false)
  const reviewer = app.access.design || app.access.publish
  const live = app.live
  const unpublished = !live || app.unpublished_changes
  if (live && !unpublished && wantsDraft) setWantsDraft(false)
  const draft = !!app.draft && reviewer && unpublished && (wantsDraft || !live)
  const liveNumber = live?.number
  const version = app.version
  const requireAgentConsent = onAgentConsentRequired !== undefined
  const liveTransport = useMemo(
    () =>
      httpTransport(base, liveNumber, {
        screen,
        requireAgentConsent,
        onNetworkError: async (action, operation) => {
          const answer = await saveDropped(base, liveNumber, action, operation)
          if (answer) setQueued(true)
          return answer
        },
      }),
    [base, liveNumber, screen, requireAgentConsent],
  )

  if (!live && !draft) {
    return (
      <EmptyState title={t('apps.notPublished')}>
        <p>{t('apps.stage.notPublished')}</p>
      </EmptyState>
    )
  }
  const toggle = live && reviewer && app.unpublished_changes
  return (
    <div className="apps-stage" data-stage={draft ? 'draft' : 'live'}>
      <div className="apps-stage-head">
        <Badge tone={draft ? 'neutral' : 'success'} icon={draft ? 'edit' : undefined}>
          {draft ? t('apps.stage.draft') : t('apps.stage.live', { number: live?.number ?? 0 })}
        </Badge>
        {!draft && live && !Number.isNaN(Date.parse(live.published_at)) && (
          <span className="apps-stage-date">{t('apps.publishedOn', { date: f.date(live.published_at) })}</span>
        )}
        {toggle && (
          <Button size="sm" onClick={() => setWantsDraft((d) => !d)}>
            {draft ? t('apps.stage.showLive') : t('apps.stage.showDraft')}
          </Button>
        )}
      </div>
      {draft && <p className="apps-note">{t('apps.stage.draftNote')}</p>}
      {!draft && live && reviewer && app.unpublished_changes && (
        <p className="apps-note" role={builder ? 'status' : undefined}>
          {t(builder ? 'apps.stage.newDraft' : 'apps.stage.unpublishedNote')}
        </p>
      )}
      {!draft && live && builder && !(reviewer && app.unpublished_changes) && (
        <p className="apps-note">{t(reviewer ? 'apps.stage.nothingUnpublished' : 'apps.stage.liveNote')}</p>
      )}
      {queued && !draft && (
        <p className="apps-note" role="status">
          {t('apps.stage.queued')}
        </p>
      )}
      {live && (
        <div hidden={draft}>
          <AppView
            key={live.number}
            surfaceId={`app-${app.id}`}
            label={app.name}
            release={live}
            reloadKey={reloadKey}
            onAction={onAction}
            onAgentConsentRequired={onAgentConsentRequired}
            transport={liveTransport}
          />
        </div>
      )}
      {draft && (
        <DraftView
          key={`draft-${version}`}
          base={base}
          screen={screen}
          surfaceId={`app-${app.id}`}
          label={app.name}
          release={app.draft ?? undefined}
          reloadKey={reloadKey}
          onAction={onAction}
        />
      )}
    </div>
  )
}

function DraftView({
  base,
  screen,
  ...view
}: Omit<ComponentProps<typeof AppView>, 'transport'> & { base: string; screen?: string }) {
  const transport = useMemo(() => httpTransport(base, 'draft', { screen }), [base, screen])
  return <AppView {...view} transport={transport} />
}
