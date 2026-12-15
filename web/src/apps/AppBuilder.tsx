import { type FormEvent, useCallback, useEffect, useEffectEvent, useRef, useState } from 'react'
import { ApiError, type App, api, type Conversation, type Space, ws } from '../api'
import { ConversationView } from '../conversations/ConversationView'
import type { History } from '../conversations/history'
import type { AppRef } from '../conversations/transcript'
import type { EventSourceFactory } from '../conversations/useConversationStream'
import { browserLocale, useT } from '../i18n'
import { useLoad } from '../load'
import { usePageNarrow } from '../media'
import { useMounted } from '../mounted'
import { Link, routePath, useNavigate, usePlaceTitle } from '../router'
import { steps } from '../session'
import { spaceLabel } from '../spaces'
import { Badge } from '../ui/Badge'
import { Button, ButtonLink } from '../ui/Button'
import { Field } from '../ui/Field'
import { Heading } from '../ui/Heading'
import { Notice } from '../ui/Notice'
import { Page } from '../ui/Page'
import { PageHeader } from '../ui/PageHeader'
import { SegmentedControl } from '../ui/SegmentedControl'
import { Textarea } from '../ui/Textarea'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { draftKey, readDraft, readDraftJson, writeDraft } from '../uiState'
import { AppAvatar } from './AppAvatar'
import { appError, PublishPanel } from './AppPublish'
import { AppStage } from './AppStage'
import { LoadingRows } from './AppsLoading'
import { BackToApps, BoardChooser } from './AppTemplates'
import { appPath, type BuilderRoute, builderPath, templatesPath } from './route'
import {
  AppDestination,
  checkDestination,
  type Where,
  WhereChoice,
  writableDestination,
  writableSpaces,
} from './WhereChoice'
import './AppBuilder.css'
import './Apps.css'

type Session = { space: number; app?: number; since?: number }

const BUILDER_SWITCH_WIDTH = 820

const sessionKey = (workspace: number, conversation: number) => draftKey('builder', workspace, conversation)
const lastKey = (workspace: number) => draftKey('builder', workspace, 'last')
const paneKey = (workspace: number, conversation: number) => draftKey('builder-pane', workspace, conversation)

export function lastBuilderConversation(workspace: number): number | null {
  const n = Number(readDraft(lastKey(workspace)))
  return Number.isSafeInteger(n) && n > 0 && readDraftJson<Session>(sessionKey(workspace, n)) ? n : null
}

export function AppBuilder({
  workspace,
  route,
  streams,
}: {
  workspace: number
  route: BuilderRoute
  streams?: EventSourceFactory
}) {
  const go = useNavigate()
  const conversation = route.kind === 'conversation' ? route.conversation : null
  const [started, setStarted] = useState<Record<number, Session>>({})
  const session = conversation
    ? (started[conversation] ?? readDraftJson<Session>(sessionKey(workspace, conversation)))
    : null
  if (conversation && session) {
    return (
      <BuilderSession
        key={conversation}
        workspace={workspace}
        conversation={conversation}
        initial={session}
        streams={streams}
      />
    )
  }
  return (
    <BuilderStart
      key={JSON.stringify(route)}
      workspace={workspace}
      route={route}
      onStarted={(id, next) => {
        setStarted((all) => ({ ...all, [id]: next }))
        if (!(route.kind === 'conversation' && route.conversation === id)) {
          go(builderPath(workspace, { kind: 'conversation', conversation: id }))
        }
      }}
    />
  )
}

function BuilderStart({
  workspace,
  route,
  onStarted,
}: {
  workspace: number
  route: BuilderRoute
  onStarted: (conversation: number, session: Session) => void
}) {
  const t = useT()
  const editing = route.kind === 'edit' ? route : null
  const conversation = route.kind === 'conversation' ? route.conversation : null
  const destination = route.kind === 'new' ? route.destination : undefined
  const scope = editing
    ? `edit-${editing.space}-${editing.app}`
    : conversation
      ? `build-${conversation}`
      : destination === undefined
        ? 'new'
        : `new-${destination}`
  const textKey = draftKey('builder-start', workspace, scope)
  const spaces = useLoad(() => api<{ spaces: Space[] }>(`${ws(workspace)}/spaces`).then((r) => r.spaces), [workspace])
  const target = useLoad(
    () => (editing ? api<App>(`${ws(workspace)}/spaces/${editing.space}/apps/${editing.app}`) : Promise.resolve(null)),
    [workspace, editing?.space, editing?.app],
  )
  const [description, setDescription] = useState(() => readDraft(textKey) ?? '')
  const keepText = useEffectEvent((text: string) => writeDraft(textKey, text.trim() ? text : null))
  useEffect(() => keepText(description), [description])
  const [where, setWhere] = useState<Where>('private')
  const [shared, setShared] = useState('')
  const [busy, setBusy] = useState(false)
  const adaptKey = editing ? draftKey('gallery-adapt', workspace, editing.space, editing.app) : ''
  const [adapted, setAdapted] = useState(() => !!adaptKey && readDraft(adaptKey) === '1')
  const [error, setError] = useState<string | null>(null)

  const [lostDestination, setLostDestination] = useState(false)
  const { mine, shared: sharedSpaces } = writableSpaces(spaces.data)
  const chosen = editing
    ? spaces.data?.find((s) => s.id === editing.space)
    : destination !== undefined
      ? lostDestination || spaces.loading || spaces.error
        ? undefined
        : writableDestination(spaces.data, destination)
      : where === 'private'
        ? mine
        : sharedSpaces.find((s) => String(s.id) === shared)
  const mayEdit = !editing || (target.data?.access.design && chosen?.access === 'write')
  const mounted = useMounted()

  const start = async (e: FormEvent, prepared?: string) => {
    e.preventDefault()
    const content = (prepared ?? description).trim()
    if (!content || !chosen || busy || !mayEdit) return
    setBusy(true)
    setError(null)
    const s = steps(mounted)
    try {
      const verified = destination === undefined ? chosen : s.check(await checkDestination(workspace, destination))
      if (!verified) {
        setLostDestination(true)
        return
      }
      const id =
        conversation ??
        s.check(await api<Conversation>(`${ws(workspace)}/conversations`, { method: 'POST', body: {} })).id
      const since = conversation
        ? (s.check(await api<History>(`${ws(workspace)}/conversations/${id}/entries`)).entries.at(-1)?.id ?? 0)
        : 0
      const app = target.data ?? undefined
      const place = t(verified.kind === 'private' ? 'apps.builder.prompt.private' : 'apps.builder.prompt.shared', {
        space: verified.name,
        id: String(chosen.id),
      })
      const prompt = app
        ? t('apps.builder.prompt.edit', {
            name: app.name,
            app: String(app.id),
            space: String(chosen.id),
            description: content,
          })
        : t('apps.builder.prompt.build', { where: place, description: content })
      s.check(
        await api(`${ws(workspace)}/conversations/${id}/messages`, {
          method: 'POST',
          body: {
            content: prompt,
            request_id: crypto.randomUUID?.() ?? `${Date.now()}`,
            browser_locale: browserLocale(),
          },
        }),
      )
      if (prepared && adaptKey) {
        writeDraft(adaptKey, '1')
        setAdapted(true)
      }
      if (!conversation) {
        const title = (app?.name ?? content).replace(/\s+/g, ' ').slice(0, 60)
        s.check(
          await api(`${ws(workspace)}/conversations/${id}`, { method: 'PATCH', body: { title } }).catch(
            () => undefined,
          ),
        )
      }
      writeDraft(textKey, null)
      const session: Session = { space: chosen.id, since, ...(app ? { app: app.id } : {}) }
      writeDraft(sessionKey(workspace, id), JSON.stringify(session))
      writeDraft(lastKey(workspace), String(id))
      onStarted(id, session)
    } catch (err) {
      if (s.ok()) setError(appError(err))
    } finally {
      if (mounted.current) setBusy(false)
    }
  }

  return (
    <Page width="reading" className="apps-builder-start">
      <PageHeader
        path={<BackToApps workspace={workspace} />}
        title={t(editing ? 'apps.builder.editTitle' : 'apps.builder.title')}
        help={t(editing ? 'apps.builder.editIntro' : 'apps.builder.intro')}
        actions={
          !editing && <ButtonLink href={templatesPath(workspace, destination)}>{t('apps.templates.start')}</ButtonLink>
        }
      />
      {(spaces.error || target.error) && <Notice tone="danger">{spaces.error ?? target.error}</Notice>}
      {editing && target.data && (
        <p>
          <AppAvatar name={target.data.name} icon={target.data.icon} className="apps-avatar-title" decorative />
          {chosen?.kind === 'private'
            ? t('apps.builder.editingPrivate', { name: target.data.name })
            : t('apps.builder.editing', { name: target.data.name, space: chosen ? spaceLabel(chosen) : '…' })}
        </p>
      )}
      {editing && target.data && !mayEdit && (
        <Notice tone="danger">
          {appError(new ApiError(403, '', { code: 'app_forbidden', params: { capability: 'design' } }))}
        </Notice>
      )}
      {editing &&
        target.data?.origin?.startsWith('gallery:') &&
        !target.data.live &&
        !target.data.archived_at &&
        !adapted &&
        mayEdit && (
          <Notice>
            <p>{t('apps.gallery.adapt')}</p>
            <Button disabled={busy} onClick={(e) => void start(e, t('apps.gallery.adaptPrompt'))}>
              {t('apps.gallery.adaptAction')}
            </Button>
          </Notice>
        )}
      <form className="apps-form" onSubmit={(e) => void start(e)}>
        <Field label={t(editing ? 'apps.builder.whatChange' : 'apps.builder.what')}>
          <Textarea
            rows={5}
            value={description}
            maxLength={4000}
            required
            placeholder={t(editing ? 'apps.builder.changePlaceholder' : 'apps.builder.placeholder')}
            onChange={(e) => setDescription(e.target.value)}
          />
        </Field>
        {!editing && destination === undefined && (
          <WhereChoice spaces={spaces.data} where={where} onWhere={setWhere} shared={shared} onShared={setShared} />
        )}
        {destination !== undefined && <AppDestination space={chosen} loading={spaces.loading} />}
        {error && <Notice tone="danger">{error}</Notice>}
        {conversation && (
          <p className="apps-note">
            {t('apps.builder.inThisConversation')}{' '}
            <Link href={routePath({ workspace, section: 'conversations', item: String(conversation) })}>
              {t('apps.builder.backToConversation')}
            </Link>
          </p>
        )}
        <div className="apps-actions">
          <Button type="submit" variant="primary" loading={busy} disabled={!description.trim() || !chosen || !mayEdit}>
            {t(
              editing
                ? 'apps.builder.startEdit'
                : destination === undefined
                  ? 'apps.builder.start'
                  : 'apps.buildInSpace',
            )}
          </Button>
        </div>
      </form>
    </Page>
  )
}

type Pane = 'build' | 'preview'

function BuilderSession({
  workspace,
  conversation,
  initial,
  streams,
}: {
  workspace: number
  conversation: number
  initial: Session
  streams?: EventSourceFactory
}) {
  const t = useT()
  usePlaceTitle(t('apps.builder.title'))
  const root = useRef<HTMLDivElement>(null)
  const narrow = usePageNarrow(root, BUILDER_SWITCH_WIDTH)
  const [session, setSession] = useState<Session>(initial)
  const [pane, setPane] = useState<Pane>(() =>
    readDraft(paneKey(workspace, conversation)) === 'preview' ? 'preview' : 'build',
  )
  const [save, setSave] = useState<string | null>(null)
  const [fresh, setFresh] = useState(false)
  const spaces = useLoad(() => api<{ spaces: Space[] }>(`${ws(workspace)}/spaces`).then((r) => r.spaces), [workspace])
  const base = session.app ? `${ws(workspace)}/spaces/${session.space}/apps/${session.app}` : null
  const info = useLoad(
    () =>
      base
        ? api<App>(base).catch((e: unknown) => {
            if (e instanceof ApiError && e.status === 404) return null
            throw e
          })
        : Promise.resolve(undefined),
    [base],
  )
  const reload = info.reload
  useEffect(() => {
    if (save) reload()
  }, [save, reload])

  useEffect(() => writeDraft(lastKey(workspace), String(conversation)), [workspace, conversation])
  const choose = (next: Pane) => {
    setPane(next)
    writeDraft(paneKey(workspace, conversation), next)
    if (next === 'preview') setFresh(false)
  }

  const saved = useCallback(
    (app: AppRef, id: string) => {
      setSession((s) => {
        const next: Session = { ...s, space: app.space, app: app.app }
        if (s.space === next.space && s.app === next.app) return s
        writeDraft(sessionKey(workspace, conversation), JSON.stringify(next))
        return next
      })
      setSave(id)
      setFresh(true)
    },
    [workspace, conversation],
  )

  return (
    <div ref={root} className="apps-builder" data-narrow={narrow || undefined} data-pane={pane}>
      <header className="apps-builder-bar">
        <span className="apps-builder-back">
          <BackToApps workspace={workspace} />
        </span>
        <Heading level={1} size="title" className="apps-builder-title">
          {t('apps.builder.title')}
        </Heading>
        {info.data && (
          <span className="apps-builder-state">
            <DraftMarker app={info.data} />
          </span>
        )}
        {narrow && (
          <SegmentedControl<Pane>
            label={t('apps.builder.panes')}
            size="sm"
            className="apps-builder-switch"
            value={pane}
            onChange={choose}
            options={[
              { value: 'build', label: t('apps.builder.tab.build') },
              {
                value: 'preview',
                label: (
                  <>
                    {t('apps.builder.tab.preview')}
                    {fresh && pane === 'build' && (
                      <>
                        <span className="apps-builder-dot" aria-hidden="true" />
                        <VisuallyHidden> {t('apps.builder.tab.updated')}</VisuallyHidden>
                      </>
                    )}
                  </>
                ),
              },
            ]}
          />
        )}
      </header>
      <VisuallyHidden>
        <span role="status">
          {narrow ? t(pane === 'build' ? 'apps.builder.showingBuild' : 'apps.builder.showingPreview') : ''}
        </span>
      </VisuallyHidden>
      <div className="apps-builder-panes">
        <section
          aria-label={t('apps.builder.tab.build')}
          className="apps-builder-pane"
          data-pane="build"
          onFocusCapture={narrow ? undefined : () => setPane('build')}
          data-active={!narrow || pane === 'build'}
          inert={narrow && pane !== 'build' ? true : undefined}
        >
          <ConversationView
            workspace={workspace}
            id={conversation}
            backHref={routePath({ workspace, section: 'apps' })}
            onChanged={() => undefined}
            streams={streams}
            embedApps={false}
            onSavedApp={saved}
            savedAfter={session.since}
          />
        </section>
        <section
          aria-label={t('apps.builder.tab.preview')}
          className="apps-builder-pane"
          data-pane="preview"
          onFocusCapture={narrow ? undefined : () => setPane('preview')}
          data-active={!narrow || pane === 'preview'}
          inert={narrow && pane !== 'preview' ? true : undefined}
        >
          <BuilderPreview workspace={workspace} session={session} spaces={spaces.data} base={base} info={info} />
        </section>
      </div>
    </div>
  )
}

function DraftMarker({ app }: { app: App }) {
  const t = useT()
  if (app.archived_at) return <Badge tone="neutral">{t('apps.offlineBadge')}</Badge>
  if (!app.live)
    return (
      <Badge tone="warning" dot>
        {t('apps.notPublished')}
      </Badge>
    )
  if (app.unpublished_changes)
    return (
      <Badge tone="warning" dot>
        {t('apps.unpublishedChanges')}
      </Badge>
    )
  return (
    <Badge tone="success" dot>
      {t('apps.stage.live', { number: app.live.number })}
    </Badge>
  )
}

function BuilderPreview({
  workspace,
  session,
  spaces,
  base,
  info,
}: {
  workspace: number
  session: Session
  spaces: Space[] | undefined
  base: string | null
  info: { data?: App | null; error?: string | null; reload: () => void }
}) {
  const t = useT()
  const reload = info.reload
  const space = spaces?.find((s) => s.id === session.space)

  return (
    <div className="apps-builder-preview">
      <div className="apps-builder-preview-head">
        <Heading level={2}>
          {info.data && (
            <AppAvatar name={info.data.name} icon={info.data.icon} className="apps-avatar-title" decorative />
          )}
          {info.data?.name ?? t('apps.builder.tab.preview')}
        </Heading>
        {info.data && (
          <ButtonLink
            variant="ghost"
            size="sm"
            icon="apps"
            href={appPath(workspace, session.space, info.data.id)}
            aria-label={t('apps.openNamedInApps', { name: info.data.name })}
          >
            {t('apps.openInApps')}
          </ButtonLink>
        )}
      </div>
      {!base && <p className="apps-note">{t('apps.builder.preview.empty')}</p>}
      {info.error && <Notice tone="danger">{info.error}</Notice>}
      {base && info.data === undefined && !info.error && <LoadingRows count={1} />}
      {info.data === null && <p className="apps-note">{t('apps.unavailable')}</p>}
      {info.data?.archived_at && <p className="apps-note">{t('apps.offlineNamed', { name: info.data.name })}</p>}
      {info.data && !info.data.archived_at && space && base && (
        <>
          {info.data.access.design || info.data.access.publish ? (
            <AppStage key={base} base={base} app={info.data} builder />
          ) : (
            <p className="apps-note">
              {appError(new ApiError(403, '', { code: 'app_forbidden', params: { capability: 'design' } }))}
            </p>
          )}
          {info.data.needs_board && info.data.access.design && (
            <BoardChooser workspace={workspace} base={base} app={info.data} spaces={spaces} onChanged={reload} />
          )}
          <PublishPanel
            base={base}
            spaceBase={`${ws(workspace)}/spaces/${space.id}`}
            app={info.data}
            space={space}
            onChanged={reload}
          />
        </>
      )}
      {info.data && !info.data.archived_at && spaces && !space && <p className="apps-note">{t('apps.unavailable')}</p>}
    </div>
  )
}
