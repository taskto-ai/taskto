import { useEffect, useId, useRef, useState } from 'react'
import { type App, api, type Space, ws } from '../api'
import { useOnline } from '../connection'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { OfflinePanel } from '../offline/OfflinePanel'
import { BRAND } from '../shell/nav'
import { Button, ButtonLink } from '../ui/Button'
import { MenuItem, MoreMenu } from '../ui/Menu'
import { Notice } from '../ui/Notice'
import { Page } from '../ui/Page'
import { PageHeader } from '../ui/PageHeader'
import { Skeleton } from '../ui/Skeleton'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { useAgentConsent } from './AgentConsent'
import { AppAbout } from './AppAbout'
import { AppAvatar } from './AppAvatar'
import { AppEffects } from './AppEffects'
import { PublishPanel } from './AppPublish'
import { AppRecords, RecordsEntry, readsRecords } from './AppRecords'
import { AppSchedules } from './AppSchedules'
import { AppStage } from './AppStage'
import { BackToApps } from './AppTemplates'
import { appPath, builderPath, openRunWindow, runPath } from './route'
import './LaunchedApp.css'

export function LaunchedApp(props: Parameters<typeof LaunchedAppInner>[0]) {
  return <LaunchedAppInner key={`${props.workspace}/${props.space}/${props.app}/${props.screen ?? ''}`} {...props} />
}

function LaunchedAppInner({
  workspace,
  space,
  app,
  writable,
  screen,
  spaceInfo,
  standalone = false,
}: {
  workspace: number
  space: number
  app: number
  writable: boolean
  screen?: string
  spaceInfo?: Space
  standalone?: boolean
}) {
  const base = `${ws(workspace)}/spaces/${space}/apps/${app}`
  const info = useLoad(() => api<App>(base), [base])
  const [restored, setRestored] = useState(0)
  const [actions, setActions] = useState(0)
  const [recordsOpen, setRecordsOpen] = useState(false)
  const recordsId = useId()
  const menuHost = useRef<HTMLSpanElement>(null)
  const leaveRecords = useRef<((go: () => void) => void) | null>(null)
  const closeRecords = (fromInside: boolean) => {
    const go = () => {
      setRecordsOpen(false)
      if (fromInside) menuHost.current?.querySelector('button')?.focus()
    }
    if (leaveRecords.current) leaveRecords.current(go)
    else go()
  }
  const t = useT()
  const online = useOnline()
  const offlineHint = useId()
  const data = info.data
  const consent = useAgentConsent(base, workspace, !!data?.live && !data.archived_at)
  const restore = async () => {
    if (!data) return
    try {
      await api<App>(base, { method: 'PATCH', body: { version: data.version, archived: false } })
    } finally {
      info.reload()
    }
  }
  const running = data && !data.archived_at
  const [offersPublish, setOffersPublish] = useState(false)
  const unpublished = !!data && (!data.live || data.unpublished_changes)
  const mayPublishHere = !standalone && !!running && writable && (data.access.design || data.access.publish)
  if (mayPublishHere && unpublished && !offersPublish) setOffersPublish(true)
  const revoke = !!consent.consent?.granted
  const showRecords = !!running && readsRecords(data.access)
  const showOpenElsewhere = !standalone && !!running
  const hasMenu = showRecords || showOpenElsewhere || (!!running && revoke)
  const name = data?.name
  useEffect(() => {
    if (!standalone || !name) return
    const before = document.title
    document.title = `${name} – ${BRAND}`
    return () => {
      document.title = before
    }
  }, [standalone, name])

  const notes = running
    ? [
        !writable && t('apps.viewOnly'),
        writable && !data.access.submit && data.access.modify_records === 'none' && t('apps.noDataChanges'),
        data.access.read_records === 'own' && t('apps.ownRecords'),
      ].filter((n): n is string => !!n)
    : []

  return (
    <Page
      layout={standalone ? 'workspace' : 'collection'}
      className="ui-launched-app"
      data-standalone={standalone || undefined}
    >
      <PageHeader
        path={standalone ? undefined : <BackToApps workspace={workspace} />}
        titleText={data ? data.name : t('apps.app')}
        title={
          data ? (
            <>
              <AppAvatar name={data.name} icon={data.icon} size="lg" className="apps-avatar-title" decorative />
              {data.name}
            </>
          ) : (
            t('apps.app')
          )
        }
        help={notes.length > 0 ? notes.join(' ') : undefined}
        actions={
          (standalone || running) && (
            <>
              {standalone && (
                <ButtonLink variant="ghost" icon="apps" href={appPath(workspace, space, app, screen)}>
                  {t('apps.openInTaskto')}
                </ButtonLink>
              )}
              {!standalone &&
                running &&
                writable &&
                data.access.design &&
                (online ? (
                  <ButtonLink
                    icon="edit"
                    href={builderPath(workspace, { kind: 'edit', space, app })}
                    aria-label={t('apps.builder.editNamed', { name: data.name })}
                  >
                    {t('apps.builder.edit')}
                  </ButtonLink>
                ) : (
                  <>
                    <Button
                      icon="edit"
                      disabled
                      title={t('offline.needsConnection')}
                      aria-label={t('apps.builder.editNamed', { name: data.name })}
                      aria-describedby={offlineHint}
                    >
                      {t('apps.builder.edit')}
                    </Button>
                    <VisuallyHidden>
                      <span id={offlineHint}>{t('offline.needsConnection')}</span>
                    </VisuallyHidden>
                  </>
                ))}
              {hasMenu && (
                <span ref={menuHost}>
                  <MoreMenu>
                    {showRecords && (
                      <MenuItem
                        icon="file"
                        checkbox
                        checked={recordsOpen}
                        onSelect={() => (recordsOpen ? closeRecords(false) : setRecordsOpen(true))}
                      >
                        {t('apps.records.open')}
                      </MenuItem>
                    )}
                    {showOpenElsewhere && (
                      <>
                        <MenuItem icon="browser" onSelect={() => openRunWindow(workspace, space, app, screen)}>
                          {t('apps.openWindow')}
                        </MenuItem>
                        <MenuItem
                          icon="arrow"
                          onSelect={() =>
                            window.open(runPath(workspace, space, app, screen), '_blank', 'noopener,noreferrer')
                          }
                        >
                          {t('apps.openTab')}
                        </MenuItem>
                      </>
                    )}
                    {running && revoke && (
                      <MenuItem icon="stop" disabled={consent.busy} onSelect={consent.revoke}>
                        {t('apps.agentConsent.revoke')}
                      </MenuItem>
                    )}
                  </MoreMenu>
                </span>
              )}
            </>
          )
        }
      />
      {consent.revoked && <Notice tone="success">{t('apps.agentConsent.revoked')}</Notice>}
      {consent.error && !consent.dialog && <Notice tone="danger">{consent.error}</Notice>}
      {consent.dialog}
      {info.error && <Notice tone="danger">{info.error}</Notice>}
      {!data && !info.error && (
        <div className="ui-launched-loading" role="status">
          <VisuallyHidden>{t('app.loading')}</VisuallyHidden>
          <Skeleton shape="block" height="calc(var(--space-16) * 4)" />
        </div>
      )}
      {data?.archived_at && (
        <Notice
          tone="neutral"
          action={
            writable &&
            data.access.publish && (
              <Button variant="primary" onClick={restore}>
                {t('apps.restore')}
              </Button>
            )
          }
        >
          {t('apps.offlineNotice')}
        </Notice>
      )}
      {running && (
        <>
          <AppStage
            key={screen ?? ''}
            base={base}
            app={data}
            reloadKey={restored}
            screen={screen}
            onAgentConsentRequired={() => consent.ask(false, true)}
            onAction={() => setActions((n) => n + 1)}
          />
          {mayPublishHere && offersPublish && spaceInfo && (
            <PublishPanel
              base={base}
              spaceBase={`${ws(workspace)}/spaces/${space}`}
              app={data}
              space={spaceInfo}
              onChanged={info.reload}
              headingLevel={2}
            />
          )}
          <AppAbout locked={recordsOpen && showRecords} onCollapseLocked={() => closeRecords(false)}>
            <AppEffects
              workspace={workspace}
              base={base}
              writable={writable}
              reloadKey={actions}
              allowAgentRetry={(force) => consent.ask(true, force)}
            />
            <AppSchedules base={base} canChange={writable && data.access.publish} definition={data.live?.definition} />
            {showRecords && !recordsOpen && <RecordsEntry controls={recordsId} onOpen={() => setRecordsOpen(true)} />}
            <AppRecords
              id={recordsId}
              open={recordsOpen}
              onClose={() => closeRecords(true)}
              leaveRef={leaveRecords}
              base={base}
              appId={app}
              access={data.access}
              writable={writable}
              definition={data.live?.definition}
              release={data.live?.number}
              onRestored={() => setRestored((n) => n + 1)}
            />
            <OfflinePanel workspace={workspace} space={space} app={data} spaceInfo={spaceInfo} />
          </AppAbout>
        </>
      )}
    </Page>
  )
}
