import { type FormEvent, useId, useState } from 'react'
import {
  type App,
  type AppRole,
  type AppTemplate,
  api,
  type Board,
  errorText,
  forAccount,
  type Space,
  ws,
} from '../api'
import type { AppGalleryApp } from '../api.gen'
import { has, type Key, useFormat, useLocale, useT } from '../i18n'
import { useLoad } from '../load'
import { COARSE, useMediaQuery } from '../media'
import { useMounted } from '../mounted'
import { routePath, useNavigate } from '../router'
import { sameLogin, sessionUser, steps } from '../session'
import { packLocale } from '../settings/starterPacks'
import { spaceLabel } from '../spaces'
import { Badge } from '../ui/Badge'
import { Button, ButtonLink } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { EmptyState } from '../ui/EmptyState'
import { Field } from '../ui/Field'
import { Heading } from '../ui/Heading'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Page } from '../ui/Page'
import { PageHeader } from '../ui/PageHeader'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { Select } from '../ui/Select'
import { AppAvatar } from './AppAvatar'
import { appError, PublishPanel } from './AppPublish'
import { AppStage } from './AppStage'
import { LoadingRows } from './AppsLoading'
import { readBuilderResult, useRecheck } from './builderSession'
import { GalleryPreviews } from './GalleryPreviews'
import { GalleryReviews } from './GalleryReviews'
import { appPath, builderPath, installedPath } from './route'
import {
  AppDestination,
  checkDestination,
  type Where,
  WhereChoice,
  writableDestination,
  writableSpaces,
} from './WhereChoice'
import './Apps.css'

function templateText(tpl: AppTemplate, part: 'name' | 'description', t: (k: Key) => string): string {
  const key = `apps.templates.items.${tpl.id.replaceAll('-', '_')}.${part}`
  return has(key) ? t(key as Key) : tpl[part]
}

export type BoardChoice = { space: Space; board: Board }

export function useWritableBoards(workspace: number, spaces: Space[] | undefined) {
  const writable = (spaces ?? []).filter((s) => s.access === 'write' && !s.archived_at)
  const key = writable.map((s) => s.id).join(',')
  return useLoad<BoardChoice[]>(async () => {
    const all = await Promise.all(
      writable.map(async (space) => {
        const r = await api<{ boards: Board[] }>(`${ws(workspace)}/spaces/${space.id}/boards`).catch(() => ({
          boards: [] as Board[],
        }))
        return r.boards.filter((b) => !b.archived_at).map((board) => ({ space, board }))
      }),
    )
    return all.flat()
  }, [workspace, key])
}

function BoardField({
  choices,
  value,
  onChange,
  hint,
}: {
  choices: BoardChoice[] | undefined
  value: string
  onChange: (v: string) => void
  hint?: string
}) {
  const t = useT()
  const none = choices !== undefined && choices.length === 0
  return (
    <Field
      label={t('apps.templates.board')}
      hint={[hint, none ? t('apps.templates.noBoards') : ''].filter(Boolean).join(' ') || undefined}
    >
      <Select value={value} onChange={(e) => onChange(e.target.value)} required>
        <option value="">{t('apps.templates.chooseBoard')}</option>
        {(choices ?? []).map((c) => (
          <option key={`${c.space.id}:${c.board.id}`} value={`${c.space.id}:${c.board.id}`}>
            {c.space.kind === 'private'
              ? c.board.name
              : t('apps.templates.boardIn', { board: c.board.name, space: spaceLabel(c.space) })}
          </option>
        ))}
      </Select>
    </Field>
  )
}

type Listed = { space: number | undefined; apps: App[] }

function sameName(a: string, b: string): boolean {
  return a.trim().toLowerCase() === b.trim().toLowerCase()
}

function parseChoice(v: string): { space_id: number; board_id: number } | null {
  const [s, b] = v.split(':').map(Number)
  return s && b ? { space_id: s, board_id: b } : null
}

function TemplateFacts({ template }: { template: AppTemplate }) {
  const t = useT()
  return (
    <ul className="apps-facts">
      <li>
        <Badge>
          {t(template.recommended_space === 'private' ? 'apps.templates.forPrivate' : 'apps.templates.forShared')}
        </Badge>
      </li>
      {template.captures.length > 0 && (
        <li>
          <Badge>
            {t('apps.templates.captures', {
              kinds: template.captures.map((c) => t(`apps.templates.capture.${c}`)).join(', '),
            })}
          </Badge>
        </li>
      )}
      {template.needs_board && (
        <li>
          <Badge>{t('apps.templates.needsBoard')}</Badge>
        </li>
      )}
      {template.widgets.length > 0 && (
        <li>
          <Badge>{t('apps.templates.widgets')}</Badge>
        </li>
      )}
    </ul>
  )
}

type GalleryTemplate = AppTemplate & Pick<AppGalleryApp, 'votes' | 'voted' | 'vote_revision'>

function Vote({
  workspace,
  template,
  reload,
  loading,
}: {
  workspace: number
  template: GalleryTemplate
  reload: () => void
  loading?: boolean
}) {
  const t = useT()
  const f = useFormat()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  if (!template.vote_revision) return null
  const save = async () => {
    setBusy(true)
    setError('')
    try {
      await api(`${ws(workspace)}/app-gallery/${template.id}/vote`, {
        method: 'PUT',
        body: { voted: !template.voted, revision: template.vote_revision },
      })
      reload()
    } catch (e) {
      setError(errorText(e))
      reload()
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="apps-stack">
      <Button
        size="sm"
        variant="ghost"
        aria-pressed={template.voted}
        aria-label={t(template.voted ? 'apps.gallery.removeNamedVote' : 'apps.gallery.voteNamed', {
          name: template.name,
          count: f.number(template.votes),
        })}
        disabled={busy || loading}
        onClick={() => void save()}
      >
        {t(template.voted ? 'apps.gallery.unvote' : 'apps.gallery.vote', { count: f.number(template.votes) })}
      </Button>
      {error && <Notice tone="danger">{error}</Notice>}
    </div>
  )
}

export function TemplatesPage({ workspace, destination }: { workspace: number; destination?: number }) {
  const t = useT()
  const templates = useLoad(
    () => api<{ templates: AppTemplate[] }>(`${ws(workspace)}/app-templates`).then((r) => r.templates),
    [workspace],
  )
  const gallery = useLoad(
    () => api<{ apps: GalleryTemplate[]; status: string; expires_at: string | null }>(`${ws(workspace)}/app-gallery`),
    [workspace],
  )
  const spaces = useLoad(() => api<{ spaces: Space[] }>(`${ws(workspace)}/spaces`).then((r) => r.spaces), [workspace])
  const [lostDestination, setLostDestination] = useState(false)
  const space = destination === undefined || lostDestination ? undefined : writableDestination(spaces.data, destination)
  const mayChoose = destination === undefined || (!!space && !spaces.loading && !spaces.error)
  const [chosen, setChosen] = useState<{ template: AppTemplate; gallery: boolean } | null>(null)

  return (
    <Page layout="collection">
      <PageHeader
        path={<BackToApps workspace={workspace} />}
        title={t('apps.templates.title')}
        help={t('apps.templates.intro')}
        actions={
          destination !== undefined &&
          mayChoose && (
            <ButtonLink href={builderPath(workspace, { kind: 'new', destination })}>
              {t('apps.builder.build')}
            </ButtonLink>
          )
        }
      />
      {destination !== undefined && <AppDestination space={space} loading={spaces.loading} />}
      {(templates.error || spaces.error) && <Notice tone="danger">{templates.error ?? spaces.error}</Notice>}
      {!templates.data && !templates.error && <LoadingRows count={3} />}
      {templates.data && templates.data.length > 0 && (
        <Panel>
          <Rows label={t('apps.templates.title')}>
            {templates.data.map((tpl) => {
              const name = templateText(tpl, 'name', t)
              return (
                <Row
                  key={tpl.id}
                  leading={<AppAvatar name={name} icon={tpl.icon} size="lg" decorative />}
                  title={name}
                  detail={
                    <>
                      <span className="apps-detail-line">{templateText(tpl, 'description', t)}</span>
                      <TemplateFacts template={tpl} />
                    </>
                  }
                  actions={
                    <Button
                      size="sm"
                      disabled={!mayChoose}
                      aria-label={t('apps.templates.useNamed', { name })}
                      onClick={() => setChosen({ template: tpl, gallery: false })}
                    >
                      {t('apps.templates.use')}
                    </Button>
                  }
                />
              )
            })}
          </Rows>
        </Panel>
      )}
      <GalleryReviews key={workspace} workspace={workspace} />
      {templates.data && !gallery.data && !gallery.error && <LoadingRows count={1} />}
      {gallery.error && <Notice tone="neutral">{t('apps.gallery.unavailable')}</Notice>}
      {templates.data?.length === 0 && gallery.data?.apps.length === 0 && (
        <EmptyState
          title={t('apps.templates.none')}
          level={2}
          actions={
            destination === undefined &&
            spaces.data?.some((space) => space.access === 'write' && !space.archived_at) && (
              <ButtonLink variant="primary" href={builderPath(workspace)}>
                {t('apps.builder.build')}
              </ButtonLink>
            )
          }
        />
      )}
      {gallery.data?.status === 'off' && <p className="apps-note">{t('apps.gallery.off')}</p>}
      {gallery.data && gallery.data.apps.length > 0 && (
        <>
          <Heading level={2}>{t('apps.gallery.title')}</Heading>
          <p>{t('apps.gallery.intro')}</p>
          <Panel>
            <Rows label={t('apps.gallery.title')}>
              {gallery.data.apps.map((tpl) => (
                <Row
                  key={tpl.id}
                  leading={<AppAvatar name={tpl.name} icon={tpl.icon} size="lg" decorative />}
                  title={tpl.name}
                  detail={
                    <>
                      <span className="apps-detail-line">{tpl.description}</span>
                      <TemplateFacts template={tpl} />
                    </>
                  }
                  actions={
                    <div className="apps-actions">
                      <Vote
                        key={`${workspace}-${tpl.id}`}
                        workspace={workspace}
                        template={tpl}
                        reload={gallery.reload}
                        loading={gallery.loading}
                      />
                      <Button
                        size="sm"
                        disabled={!mayChoose}
                        aria-label={t('apps.templates.useNamed', { name: tpl.name })}
                        onClick={() => setChosen({ template: tpl, gallery: true })}
                      >
                        {t('apps.templates.use')}
                      </Button>
                    </div>
                  }
                />
              ))}
            </Rows>
          </Panel>
        </>
      )}
      {chosen && (
        <InstallDialog
          key={`${chosen.gallery}:${chosen.template.id}`}
          workspace={workspace}
          template={chosen.template}
          gallery={chosen.gallery}
          spaces={lostDestination ? undefined : spaces.data}
          destination={destination}
          onDestinationLost={() => setLostDestination(true)}
          onClose={() => setChosen(null)}
        />
      )}
    </Page>
  )
}

export function BackToApps({ workspace }: { workspace: number }) {
  const t = useT()
  return (
    <ButtonLink variant="ghost" size="sm" icon="back" edge="start" href={routePath({ workspace, section: 'apps' })}>
      {t('apps.all')}
    </ButtonLink>
  )
}

function InstallDialog({
  workspace,
  template,
  gallery,
  spaces,
  destination,
  onDestinationLost,
  onClose,
}: {
  workspace: number
  template: AppTemplate
  gallery: boolean
  spaces: Space[] | undefined
  destination?: number
  onDestinationLost: () => void
  onClose: () => void
}) {
  const t = useT()
  const locale = packLocale(useLocale())
  const go = useNavigate()
  const formId = useId()
  const touch = useMediaQuery(COARSE)
  const { mine, shared: sharedSpaces } = writableSpaces(spaces)
  const [name, setName] = useState(gallery ? template.name : templateText(template, 'name', t))
  const [where, setWhere] = useState<Where>('private')
  const [shared, setShared] = useState('')
  const [board, setBoard] = useState('')
  const [busy, setBusy] = useState(false)
  const mounted = useMounted()
  const [error, setError] = useState<string | null>(null)
  const boards = useWritableBoards(workspace, template.needs_board ? spaces : undefined)
  const space =
    destination === undefined
      ? where === 'private'
        ? mine
        : sharedSpaces.find((s) => String(s.id) === shared)
      : writableDestination(spaces, destination)
  const audience = space?.kind ?? where
  const target = parseChoice(board)
  const reasonId = useId()
  const spaceId = space?.id
  const existing = useLoad(() => {
    if (spaceId === undefined) return Promise.resolve<Listed>({ space: spaceId, apps: [] })
    const same = sameLogin()
    const user = sessionUser()
    return api<{ apps: App[] } | null>(`${ws(workspace)}/spaces/${spaceId}/apps?archived=true`, {
      headers: user === null ? {} : forAccount(user),
    }).then(
      (r): Listed => ({ space: spaceId, apps: same() && Array.isArray(r?.apps) ? r.apps : [] }),
      (): Listed => ({ space: spaceId, apps: [] }),
    )
  }, [workspace, spaceId])
  const checked = existing.data?.space === spaceId
  const reason = !space
    ? 'space'
    : !name.trim()
      ? 'name'
      : template.needs_board && !target
        ? 'board'
        : checked
          ? undefined
          : 'checking'
  const ready = reason === undefined
  const taken = checked && !!existing.data?.apps.some((a) => sameName(a.name, name))

  const install = async (e: FormEvent) => {
    e.preventDefault()
    if (!space || busy || !ready) return
    setBusy(true)
    setError(null)
    const s = steps(mounted)
    try {
      if (destination !== undefined && !s.check(await checkDestination(workspace, destination))) {
        onDestinationLost()
        setBusy(false)
        return
      }
      const made = await api<App>(
        `${ws(workspace)}/spaces/${space.id}/${gallery ? 'app-gallery' : 'app-templates'}/${template.id}/install`,
        {
          method: 'POST',
          body: {
            name: name.trim(),
            ...(template.needs_board && target ? { board: target } : {}),
            ...(gallery ? {} : { locale }),
          },
        },
      )
      if (s.ok())
        return go(
          gallery
            ? builderPath(workspace, { kind: 'edit', space: space.id, app: made.id })
            : installedPath(workspace, space.id, made.id),
        )
    } catch (err) {
      if (s.ok()) setError(appError(err))
    }
    if (mounted.current) setBusy(false)
  }

  return (
    <Dialog
      open
      onClose={onClose}
      dismissible={!busy}
      title={t('apps.templates.useNamed', { name: gallery ? template.name : templateText(template, 'name', t) })}
      description={t('apps.templates.draftNote')}
      focusFirstField={!touch}
      actions={
        <>
          <Button disabled={busy} onClick={onClose}>
            {t('common.cancel')}
          </Button>
          <Button
            variant="primary"
            type="submit"
            form={formId}
            loading={busy}
            disabled={!ready}
            aria-describedby={reason ? reasonId : undefined}
          >
            {t(destination === undefined ? 'apps.templates.install' : 'apps.installInSpace')}
          </Button>
        </>
      }
    >
      <form id={formId} className="apps-form" onSubmit={install}>
        <Field label={t('apps.name')}>
          <Input
            value={name}
            maxLength={100}
            required
            autoComplete="off"
            onChange={(e) => setName(e.target.value)}
            data-autofocus
          />
        </Field>
        {destination === undefined ? (
          <WhereChoice spaces={spaces} where={where} onWhere={setWhere} shared={shared} onShared={setShared} />
        ) : (
          <AppDestination space={space} />
        )}
        {audience === 'shared' && template.roles && <RolesNote roles={template.roles} />}
        {space && audience !== template.recommended_space && (
          <p className="apps-note">
            {t(
              template.recommended_space === 'shared' ? 'apps.templates.betterShared' : 'apps.templates.betterPrivate',
            )}
          </p>
        )}
        {template.needs_board && (
          <BoardField choices={boards.data} value={board} onChange={setBoard} hint={t('apps.templates.boardNote')} />
        )}
        {taken && <Notice tone="warning">{t('apps.templates.nameTaken', { name: name.trim() })}</Notice>}
        {reason && (
          <p className="apps-note" id={reasonId}>
            {t(`apps.templates.why.${reason}`)}
          </p>
        )}
        {error && <Notice tone="danger">{error}</Notice>}
      </form>
    </Dialog>
  )
}

function RolesNote({ roles }: { roles: NonNullable<AppTemplate['roles']> }) {
  const t = useT()
  const names = (list: AppRole[]) => list.map((r) => t(`apps.roles.${r}`)).join(', ')
  return (
    <p className="apps-note">
      {roles.members && roles.members.length > 0
        ? t('apps.templates.rolesShared', { installer: names(roles.installer), members: names(roles.members) })
        : t('apps.templates.rolesInstaller', { installer: names(roles.installer) })}
    </p>
  )
}

export function BoardChooser({
  workspace,
  base,
  app,
  spaces,
  onChanged,
}: {
  workspace: number
  base: string
  app: App
  spaces: Space[] | undefined
  onChanged: () => void
}) {
  const t = useT()
  const boards = useWritableBoards(workspace, spaces)
  const [board, setBoard] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const target = parseChoice(board)
  const choose = async (e: FormEvent) => {
    e.preventDefault()
    if (!target) return
    setBusy(true)
    setError(null)
    try {
      await api<App>(`${base}/effect-board`, { method: 'POST', body: { version: app.version, ...target } })
      onChanged()
    } catch (err) {
      setError(appError(err, app.name))
      onChanged()
    } finally {
      setBusy(false)
    }
  }
  return (
    <Panel plain>
      <form className="apps-form" onSubmit={choose} aria-label={t('apps.templates.board')}>
        <p>{t('apps.templates.boardNeeded')}</p>
        <BoardField choices={boards.data} value={board} onChange={setBoard} />
        {error && <Notice tone="danger">{error}</Notice>}
        <div className="apps-actions">
          <Button variant="primary" type="submit" loading={busy} disabled={!target}>
            {t('apps.templates.useBoard')}
          </Button>
        </div>
      </form>
    </Panel>
  )
}

export function InstalledApp({
  workspace,
  space,
  app,
  result,
}: {
  workspace: number
  space: number
  app: number
  result?: { conversation: number; createdAt: string; error: string | null }
}) {
  const t = useT()
  const base = `${ws(workspace)}/spaces/${space}/apps/${app}`
  const spaces = useLoad(() => api<{ spaces: Space[] }>(`${ws(workspace)}/spaces`).then((r) => r.spaces), [workspace])
  const info = useLoad(async () => {
    if (!result) return api<App>(base)
    return readBuilderResult(workspace, space, app, result.createdAt)
  }, [base, result?.createdAt])
  useRecheck(info.reload, !!result)
  const data = info.data
  const error = info.error ?? spaces.error ?? result?.error
  const where = spaces.data?.find((s) => s.id === space)
  const mayReview = !!data && (data.access.design || data.access.publish)

  return (
    <Page layout="collection">
      <PageHeader
        path={
          result ? (
            <ButtonLink
              variant="ghost"
              href={builderPath(workspace, { kind: 'conversation', conversation: result.conversation })}
            >
              {t('apps.builder.backToBuilder')}
            </ButtonLink>
          ) : (
            <BackToApps workspace={workspace} />
          )
        }
        titleText={data?.name}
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
        help={
          data && !data.live
            ? t('apps.templates.installedNote')
            : data && !mayReview && !data.archived_at
              ? t('apps.templates.liveForUsers')
              : undefined
        }
        actions={
          data?.live &&
          (!result || (data.access.view && !data.archived_at)) && (
            <ButtonLink href={appPath(workspace, space, app)}>
              {t('apps.openNamedInApps', { name: data.name })}
            </ButtonLink>
          )
        }
      />
      {error && <Notice tone="danger">{error}</Notice>}
      {data === undefined && !info.error && <LoadingRows count={1} />}
      {data === null && !info.error && <Notice>{t('apps.unavailable')}</Notice>}
      {result && data?.archived_at && <Notice>{t('apps.offlineNamed', { name: data.name })}</Notice>}
      {data && !(result && data.archived_at) && (
        <>
          {data.origin?.startsWith('gallery:') && <p>{t('apps.gallery.origin')}</p>}
          <GalleryPreviews key={base} base={base} app={data} reload={info.reload} />
          {mayReview ? (
            <AppStage key={`${base}-${data.version}`} base={base} app={data} builder />
          ) : (
            <p className="apps-note">{t('apps.templates.noReview')}</p>
          )}
          {data.needs_board && data.access.design && (
            <BoardChooser workspace={workspace} base={base} app={data} spaces={spaces.data} onChanged={info.reload} />
          )}
          {where && mayReview && (
            <PublishPanel
              base={base}
              spaceBase={`${ws(workspace)}/spaces/${space}`}
              app={data}
              space={where}
              onChanged={info.reload}
              headingLevel={2}
            />
          )}
        </>
      )}
    </Page>
  )
}

export function DuplicateDialog({
  workspace,
  space,
  app,
  spaces,
  onClose,
}: {
  workspace: number
  space: Space
  app: App
  spaces: Space[]
  onClose: () => void
}) {
  const t = useT()
  const go = useNavigate()
  const formId = useId()
  const mine = spaces.find((s) => s.kind === 'private')
  const [name, setName] = useState(t('apps.duplicate.defaultName', { name: app.name }))
  const [to, setTo] = useState(String((mine ?? spaces[0])?.id ?? space.id))
  const [busy, setBusy] = useState(false)
  const mounted = useMounted()
  const [error, setError] = useState<string | null>(null)

  const duplicate = async (e: FormEvent) => {
    e.preventDefault()
    if (busy || !name.trim()) return
    setBusy(true)
    setError(null)
    const s = steps(mounted)
    try {
      const made = await api<App>(`${ws(workspace)}/spaces/${space.id}/apps/${app.id}/duplicate`, {
        method: 'POST',
        body: { name: name.trim(), space_id: Number(to) },
      })
      if (s.ok()) return go(installedPath(workspace, made.space_id, made.id))
    } catch (err) {
      if (s.ok()) setError(errorText(err))
    }
    if (mounted.current) setBusy(false)
  }

  return (
    <Dialog
      open
      onClose={onClose}
      dismissible={!busy}
      title={t('apps.duplicate.title', { name: app.name })}
      description={t('apps.duplicate.note')}
      actions={
        <>
          <Button disabled={busy} onClick={onClose}>
            {t('common.cancel')}
          </Button>
          <Button variant="primary" type="submit" form={formId} loading={busy} disabled={!name.trim()}>
            {t('apps.duplicate.make')}
          </Button>
        </>
      }
    >
      <form id={formId} className="apps-form" onSubmit={duplicate}>
        <Field label={t('apps.name')}>
          <Input value={name} maxLength={100} required onChange={(e) => setName(e.target.value)} data-autofocus />
        </Field>
        <Field label={t('apps.duplicate.space')}>
          <Select value={to} onChange={(e) => setTo(e.target.value)} required>
            {spaces.map((s) => (
              <option key={s.id} value={s.id}>
                {spaceLabel(s)}
              </option>
            ))}
          </Select>
        </Field>
        <p className="apps-note">{t('apps.duplicate.boardsNote')}</p>
        {error && <Notice tone="danger">{error}</Notice>}
      </form>
    </Dialog>
  )
}
