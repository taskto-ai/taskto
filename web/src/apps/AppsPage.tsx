import { useCallback, useEffect, useId, useState } from 'react'
import { ApiError, type App, api, errorText, type Space, ws } from '../api'
import type { EventSourceFactory } from '../conversations/useConversationStream'
import { homeChanged } from '../home/store'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { sameSession } from '../session'
import { spaceLabel } from '../spaces'
import { ButtonLink } from '../ui/Button'
import { Details } from '../ui/Details'
import { EmptyState } from '../ui/EmptyState'
import { Heading } from '../ui/Heading'
import { modalOpen, onModalChange } from '../ui/layers'
import { Notice } from '../ui/Notice'
import { Page } from '../ui/Page'
import { PageHeader } from '../ui/PageHeader'
import { PaperPlane } from '../ui/PaperPlane'
import { Rows } from '../ui/Rows'
import { AppBuilder } from './AppBuilder'
import { AppRow } from './AppRow'
import { LoadingRows } from './AppsLoading'
import { BackToApps, InstalledApp, TemplatesPage } from './AppTemplates'
import { lastBuilderConversation, readBuilderSession, useBuilderConversation } from './builderSession'
import { LaunchedApp } from './LaunchedApp'
import {
  builderPath,
  isTemplates,
  parseBuilder,
  parseBuilderResult,
  parseInstalled,
  parseItem,
  templatesDestination,
  templatesPath,
} from './route'
import './Apps.css'

const failedCount = -1

const appsBase = (workspace: number, space: number) => `${ws(workspace)}/spaces/${space}/apps`

export function AppsPage({
  workspace,
  open,
  streams,
}: {
  workspace: number
  open?: string
  streams?: EventSourceFactory
}) {
  const spaces = useLoad(() => api<{ spaces: Space[] }>(`${ws(workspace)}/spaces`).then((r) => r.spaces), [workspace])
  const [moves, setMoves] = useState(0)
  const [counts, setCounts] = useState<Record<number, number | undefined>>({})
  const t = useT()
  const counted = useCallback((space: number, count: number | undefined) => {
    setCounts((current) => (current[space] === count ? current : { ...current, [space]: count }))
  }, [])
  const builder = parseBuilder(open)
  if (builder) return <AppBuilder key={workspace} workspace={workspace} route={builder} streams={streams} />
  const result = parseBuilderResult(open)
  if (result) return <BuilderResult key={`${workspace}-${result}`} workspace={workspace} conversation={result} />
  if (isTemplates(open))
    return <TemplatesPage key={`${workspace}:${open}`} workspace={workspace} destination={templatesDestination(open)} />
  const installed = parseInstalled(open)
  if (installed) return <InstalledApp workspace={workspace} space={installed.space} app={installed.app} />
  const launched = parseItem(open)
  if (launched) {
    const space = spaces.data?.find((s) => s.id === launched.space)
    return (
      <LaunchedApp
        workspace={workspace}
        space={launched.space}
        app={launched.app}
        writable={space?.access === 'write'}
        screen={launched.screen}
        spaceInfo={space}
      />
    )
  }
  const everyCount = spaces.data?.map((s) => counts[s.id])
  const settled = !!everyCount && everyCount.length > 0 && everyCount.every((n) => n !== undefined)
  const noApps = settled && everyCount.every((n) => n === 0)
  const canBuild = !!spaces.data?.some((s) => s.access === 'write' && !s.archived_at)
  const shared = spaces.data?.filter((s) => s.kind === 'shared')
  const group = (space: Space) => (
    <SpaceApps
      key={space.id}
      workspace={workspace}
      space={space}
      directoryEmpty={noApps}
      counted={counted}
      targets={spaces.data?.filter((t) => t.id !== space.id && t.access === 'write' && !t.archived_at) ?? []}
      moves={moves}
      moved={() => setMoves((n) => n + 1)}
    />
  )
  return (
    <Page layout="collection" className="apps-index">
      <PageHeader
        title={t('shell.sections.apps')}
        actions={
          canBuild && (
            <>
              <ButtonLink variant="ghost" href={templatesPath(workspace)}>
                {t('apps.browseTemplates')}
              </ButtonLink>
              <ButtonLink variant="primary" icon="plus" href={builderPath(workspace)}>
                {t('apps.builder.build')}
              </ButtonLink>
            </>
          )
        }
      />
      {spaces.error && <Notice tone="danger">{spaces.error}</Notice>}
      {!spaces.data && !spaces.error && <LoadingRows count={3} />}
      {spaces.data?.length === 0 && (
        <EmptyState title={t('apps.noSpaces')} level={2}>
          <p>{t('apps.noSpacesHelp')}</p>
        </EmptyState>
      )}
      {noApps && (
        <EmptyState icon={<PaperPlane landing />} title={t('apps.empty.none')} level={2}>
          <p>{t(canBuild ? 'apps.intro' : 'apps.empty.readOnly')}</p>
        </EmptyState>
      )}
      {spaces.data?.filter((s) => s.kind === 'private').map(group)}
      {shared && shared.length > 0 && (
        <div className="apps-shared">
          <Heading level={2} size="title">
            {t('apps.sharedSpaces')}
          </Heading>
          <div className="apps-spaces">{shared.map(group)}</div>
        </div>
      )}
      <ResumeBuilder key={workspace} workspace={workspace} />
    </Page>
  )
}

function ResumeBuilder({ workspace }: { workspace: number }) {
  const t = useT()
  const conversation = lastBuilderConversation(workspace)
  const { owner } = useBuilderConversation(workspace, conversation)
  const session = conversation ? readBuilderSession(workspace, conversation) : null
  if (!conversation || !owner || session?.conversationCreatedAt !== owner.created_at) return null
  return (
    <ButtonLink
      className="apps-resume"
      variant="ghost"
      icon="conversations"
      href={builderPath(workspace, { kind: 'conversation', conversation })}
    >
      {t('apps.builder.continue')}
    </ButtonLink>
  )
}

function BuilderResult({ workspace, conversation }: { workspace: number; conversation: number }) {
  const t = useT()
  const { owner, loading, error } = useBuilderConversation(workspace, conversation)
  const session = readBuilderSession(workspace, conversation)
  if (owner && session?.conversationCreatedAt === owner.created_at && session.app && session.appCreatedAt) {
    return (
      <InstalledApp
        key={`${session.space}-${session.app}-${session.appCreatedAt}`}
        workspace={workspace}
        space={session.space}
        app={session.app}
        result={{ conversation, createdAt: session.appCreatedAt, error }}
      />
    )
  }
  return (
    <Page>
      <PageHeader path={<BackToApps workspace={workspace} />} title={t('apps.app')} />
      {loading ? <LoadingRows count={1} /> : <Notice>{error ?? t('apps.builder.sessionUnavailable')}</Notice>}
    </Page>
  )
}

function SpaceApps({
  workspace,
  space,
  directoryEmpty,
  counted,
  targets,
  moves,
  moved,
}: {
  workspace: number
  space: Space
  directoryEmpty: boolean
  counted: (space: number, count: number | undefined) => void
  targets: Space[]
  moves: number
  moved: () => void
}) {
  const base = appsBase(workspace, space.id)
  const apps = useLoad(() => api<{ apps: App[] }>(`${base}?archived=true`).then((r) => r.apps), [base, moves])
  const loaded = apps.error ? failedCount : apps.data?.length
  useEffect(() => {
    counted(space.id, loaded)
    return () => counted(space.id, undefined)
  }, [counted, space.id, loaded])
  const [error, setError] = useState<string | null>(null)
  const writable = space.access === 'write' && !space.archived_at
  const shared = space.kind === 'shared'
  const t = useT()
  const headingId = useId()

  const change = async (app: App, body: { name?: string; icon?: string; archived?: boolean }) => {
    let failed: string | null = null
    const same = sameSession()
    try {
      await api<App>(`${base}/${app.id}`, { method: 'PATCH', body: { version: app.version, ...body } })
      if (same()) {
        setError(null)
        homeChanged()
      }
    } catch (e) {
      failed = e instanceof ApiError && e.status === 409 ? t('apps.changed', { name: app.name }) : errorText(e)
    }
    apps.reload()
    return failed
  }
  const move = async (app: App, to: number) => {
    try {
      await api<App>(`${base}/${app.id}/move`, { method: 'POST', body: { version: app.version, space_id: to } })
      setError(null)
      focusHeadingWhenUncovered(headingId)
      moved()
      return null
    } catch (e) {
      apps.reload()
      return errorText(e)
    }
  }

  return (
    <section className="apps-group" aria-labelledby={headingId}>
      <header className="apps-group-head">
        <Heading level={shared ? 3 : 2} size={shared ? 'section' : 'title'} id={headingId} tabIndex={-1}>
          {spaceLabel(space)}
        </Heading>
        <div className="apps-group-actions">
          <Details
            className="apps-note"
            items={[
              apps.data &&
                (apps.data.length
                  ? t('apps.count', { count: apps.data.length })
                  : !directoryEmpty && t(shared ? 'apps.empty.shared' : 'apps.empty.private')),
              !writable && t('apps.readOnlyShort'),
            ]}
          />
          {writable && (
            <ButtonLink
              variant="ghost"
              edge="end"
              icon="plus"
              href={templatesPath(workspace, space.id)}
              aria-label={t('apps.addInSpace', { space: spaceLabel(space) })}
            >
              {t('apps.add')}
            </ButtonLink>
          )}
        </div>
      </header>
      {(apps.error || error) && <Notice tone="danger">{error ?? apps.error}</Notice>}
      {!apps.data && !apps.error && <LoadingRows count={2} />}
      {apps.data && apps.data.length > 0 && (
        <Rows label={spaceLabel(space)}>
          {apps.data.map((a) => (
            <AppRow
              key={a.id}
              workspace={workspace}
              space={space}
              app={a}
              writable={writable}
              targets={targets}
              copyTo={writable ? [space, ...targets] : targets}
              spaceBase={`${ws(workspace)}/spaces/${space.id}`}
              change={change}
              move={move}
              report={setError}
              reload={apps.reload}
            />
          ))}
        </Rows>
      )}
    </section>
  )
}

function focusHeadingWhenUncovered(id: string) {
  const focus = () => document.getElementById(id)?.focus()
  if (!modalOpen()) return focus()
  const stop = onModalChange(() => {
    if (modalOpen()) return
    stop()
    queueMicrotask(focus)
  })
}
