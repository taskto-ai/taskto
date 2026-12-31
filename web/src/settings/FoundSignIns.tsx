import { api, type FoundAction, type FoundSignIn, type FoundSignInList, type Me } from '../api'
import { has, type Key, type T, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Link, routePath } from '../router'
import { SECTION_LABEL } from '../shell/nav'
import { Details } from '../ui/Details'
import { Heading } from '../ui/Heading'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { TABS } from './areas'
import { ENDED_WITH_IT, type UndoPlace, undoPlace } from './foundSignIns'
import { Alert } from './parts'

export const FOUND_SIGN_INS = '/api/me/found-sign-ins'

export function FoundSignIns({ me, workspace }: { me: Me; workspace: number }) {
  const t = useT()
  const list = useLoad(() => api<FoundSignInList>(FOUND_SIGN_INS).then((r) => r.sign_ins), [])
  if (list.error) return <Alert error={list.error} />
  if (!list.data?.length) return null
  return (
    <>
      {list.data.map((found) => (
        <Report key={found.id} found={found} me={me} workspace={workspace} />
      ))}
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
      {found.actions.length === 0 ? (
        <p className="settings-text">{t('settings.foundSignIns.none')}</p>
      ) : (
        <Rows label={t('settings.foundSignIns.did', { date: f.dateTime(found.ended_at) })}>
          {keyed(found.actions).map(([key, a]) => (
            <ActionRow key={key} action={a} me={me} workspace={workspace} />
          ))}
        </Rows>
      )}
      {found.more && <p className="settings-muted">{t('settings.foundSignIns.more')}</p>}
    </Panel>
  )
}

function keyed(actions: FoundAction[]): [string, FoundAction][] {
  const seen = new Map<string, number>()
  return actions.map((a) => {
    const base = `${a.at} ${a.action}`
    const n = seen.get(base) ?? 0
    seen.set(base, n + 1)
    return [`${base} ${n}`, a]
  })
}

function ActionRow({ action, me, workspace }: { action: FoundAction; me: Me; workspace: number }) {
  const t = useT()
  const f = useFormat()
  const key = `settings.audit.actions.${action.action}`
  const at = me.workspaces.find((w) => w.id === action.workspace_id)
  return (
    <Row
      title={has(key) ? t(key as Key) : action.action}
      detail={
        <Details
          items={[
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
  const place = undoPlace(action.action, action.workspace_id !== null)
  if (!place) return <Muted>{t('settings.foundSignIns.noUndo')}</Muted>
  const id = action.workspace_id ?? workspace
  const isAdmin = me.workspaces.find((w) => w.id === id)?.role === 'admin'
  if ((place.section === 'admin' && !isAdmin) || (place.section === 'server' && !(isAdmin && me.is_operator)))
    return <Muted>{t('settings.foundSignIns.askAdmin')}</Muted>
  const item = action.conversation !== null ? String(action.conversation) : place.item
  return (
    <Link href={routePath({ workspace: id, section: place.section, item })}>
      {t('settings.foundSignIns.open', { place: placeName(t, place) })}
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
