import { useState } from 'react'
import {
  api,
  errorText,
  type FoundAction,
  type FoundActionPage,
  type FoundGroup,
  type FoundSignIn,
  type FoundSignInList,
  type Me,
} from '../api'
import { has, type Key, type T, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Link, routePath } from '../router'
import { SECTION_LABEL } from '../shell/nav'
import { Button } from '../ui/Button'
import { Details } from '../ui/Details'
import { Heading } from '../ui/Heading'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { TABS } from './areas'
import { CHAT_PERMISSION, ENDED_WITH_IT, type UndoPlace, undoPlace } from './foundSignIns'
import { Alert } from './parts'

export const FOUND_SIGN_INS = '/api/me/found-sign-ins'

type Page<T> = { items: T[]; more: boolean }

function usePages<T extends { id: number }>(first: Page<T>, older: (before: number) => Promise<Page<T>>) {
  const [added, setAdded] = useState<Page<T> | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const items = [...first.items, ...(added?.items ?? [])]
  const showMore = async () => {
    setBusy(true)
    setError(null)
    try {
      const page = await older(items[items.length - 1].id)
      setAdded((was) => ({ items: [...(was?.items ?? []), ...page.items], more: page.more }))
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }
  return { items, more: added?.more ?? first.more, busy, error, showMore }
}

const reportsFrom = (query: string): Promise<Page<FoundSignIn>> =>
  api<FoundSignInList>(FOUND_SIGN_INS + query).then((r) => ({ items: r.sign_ins, more: r.more }))

export function FoundSignIns({ me, workspace }: { me: Me; workspace: number }) {
  const list = useLoad(() => reportsFrom(''), [])
  if (list.error) return <Alert error={list.error} />
  if (!list.data?.items.length) return null
  return <Reports first={list.data} me={me} workspace={workspace} />
}

function Reports({ first, me, workspace }: { first: Page<FoundSignIn>; me: Me; workspace: number }) {
  const t = useT()
  const reports = usePages(first, (before) => reportsFrom(`?before=${before}`))
  return (
    <>
      {reports.items.map((found) => (
        <Report key={found.id} found={found} me={me} workspace={workspace} />
      ))}
      {reports.more && (
        <Button disabled={reports.busy} onClick={reports.showMore}>
          {t('settings.foundSignIns.older')}
        </Button>
      )}
      {reports.error && <Alert error={reports.error} />}
      <p className="settings-muted">{t('settings.foundSignIns.unknown')}</p>
    </>
  )
}

function Report({ found, me, workspace }: { found: FoundSignIn; me: Me; workspace: number }) {
  const t = useT()
  const f = useFormat()
  const title = t('settings.foundSignIns.title', { date: f.dateTime(found.ended_at) })
  const device =
    found.browser && found.os
      ? t('settings.sessions.device', { browser: found.browser, os: found.os })
      : found.browser || found.os || t('settings.sessions.unknown')
  return (
    <Panel as="section" padded className="settings-panel-body" aria-label={title}>
      <Heading level={3} size="subsection">
        {title}
      </Heading>
      <p className="settings-text">
        {t('settings.foundSignIns.intro', { device, date: f.dateTime(found.started_at) })}
      </p>
      <p className="settings-text">
        {t('settings.foundSignIns.ended', {
          apps: f.number(found.desktop_logins_ended),
          access: f.number(found.access_ended),
        })}
      </p>
      {found.groups.length === 0 ? (
        <p className="settings-text">{t('settings.foundSignIns.none')}</p>
      ) : (
        <Rows label={t('settings.foundSignIns.did', { date: f.dateTime(found.ended_at) })}>
          {found.groups.map((group) => (
            <Group key={group.action} report={found.id} group={group} me={me} workspace={workspace} />
          ))}
        </Rows>
      )}
    </Panel>
  )
}

function useActionName() {
  const t = useT()
  return (action: string) => {
    const key = `settings.audit.actions.${action}`
    return has(key) ? t(key as Key) : action
  }
}

function Group({ report, group, me, workspace }: { report: number; group: FoundGroup; me: Me; workspace: number }) {
  const t = useT()
  const f = useFormat()
  const name = useActionName()(group.action)
  const actions = usePages({ items: group.actions, more: group.count > group.actions.length }, (before) =>
    api<FoundActionPage>(
      `${FOUND_SIGN_INS}/${report}/actions?action=${encodeURIComponent(group.action)}&before=${before}`,
    ).then((r) => ({ items: r.actions, more: r.more })),
  )
  return (
    <>
      {actions.items.map((a) => (
        <ActionRow key={a.id} action={a} me={me} workspace={workspace} />
      ))}
      {actions.more && (
        <Row
          title={t('settings.foundSignIns.shown', {
            action: name,
            shown: f.number(actions.items.length),
            total: f.number(group.count),
          })}
          detail={actions.error ?? undefined}
          status={
            <Button
              disabled={actions.busy}
              onClick={actions.showMore}
              aria-label={t('settings.foundSignIns.showMoreOf', { action: name })}
            >
              {t('settings.foundSignIns.showMore')}
            </Button>
          }
        />
      )}
    </>
  )
}

function ActionRow({ action, me, workspace }: { action: FoundAction; me: Me; workspace: number }) {
  const t = useT()
  const f = useFormat()
  const name = useActionName()
  const at = me.workspaces.find((w) => w.id === action.workspace_id)
  return (
    <Row
      title={name(action.action)}
      detail={
        <Details
          items={[
            action.allow_all === null
              ? ''
              : t(action.allow_all ? 'settings.foundSignIns.allowAllOn' : 'settings.foundSignIns.allowAllOff'),
            action.name ?? '',
            at?.name ?? (action.workspace_left ? t('settings.foundSignIns.left') : ''),
            f.dateTime(action.at),
          ]}
        />
      }
      status={<Undo action={action} me={me} workspace={workspace} />}
    />
  )
}

function Undo({ action, me, workspace }: { action: FoundAction; me: Me; workspace: number }) {
  const t = useT()
  if (ENDED_WITH_IT.includes(action.action)) return <Muted>{t('settings.foundSignIns.endedWithIt')}</Muted>
  if (action.workspace_left) return <Muted>{t('settings.foundSignIns.askAdmin')}</Muted>
  if (action.action === CHAT_PERMISSION && action.conversation === null)
    return <Muted>{t('settings.foundSignIns.noChat')}</Muted>
  const place = undoPlace(action.action, action.workspace_id !== null, action.personal)
  if (!place) return <Muted>{t('settings.foundSignIns.noUndo')}</Muted>
  const id = action.workspace_id ?? workspace
  const isAdmin = me.workspaces.find((w) => w.id === id)?.role === 'admin'
  if ((place.section === 'admin' && !isAdmin) || (place.section === 'server' && !(isAdmin && me.is_operator)))
    return <Muted>{t('settings.foundSignIns.askAdmin')}</Muted>
  const item = action.conversation !== null ? String(action.conversation) : place.item
  return (
    <Link href={routePath({ workspace: id, section: place.section, item })}>
      {action.conversation === null
        ? t('settings.foundSignIns.open', { place: placeName(t, place) })
        : t('settings.foundSignIns.openChat')}
    </Link>
  )
}

function placeName(t: T, place: UndoPlace): string {
  if (place.item === 'routines' && place.section === 'conversations') return t('routines.title')
  const tab = TABS.find((x) => x.area === place.section && x.tab === place.item)
  return t(tab ? tab.label : SECTION_LABEL[place.section])
}

function Muted({ children }: { children: string }) {
  return <span className="settings-muted">{children}</span>
}
