import { appPath } from '../apps/route'
import { OpenBesideButton } from '../desk/OpenBesideButton'
import { type T, useT } from '../i18n'
import { boardItem, documentItem, Link, routePath } from '../router'
import { Badge, type BadgeTone } from '../ui/Badge'
import { Disclosure } from '../ui/Disclosure'
import { Icon, type IconName } from '../ui/Icon'
import { type Changed, type ChangeKind, changeKey } from './changes'

const TONES: Record<ChangeKind, BadgeTone> = {
  created: 'success',
  edited: 'success',
  moved: 'neutral',
  deleted: 'neutral',
  restored: 'success',
  archived: 'neutral',
  commented: 'neutral',
}

const UNLINKED: ReadonlySet<ChangeKind> = new Set(['deleted', 'archived'])

type Row = { icon: IconName; name: string; folder?: string; href?: string }

function rowOf(t: T, workspace: number, c: Changed): Row {
  const href = UNLINKED.has(c.change) ? undefined : linkOf(workspace, c)
  switch (c.kind) {
    case 'doc': {
      const at = c.path.lastIndexOf('/')
      return {
        icon: 'file',
        name: c.path.slice(at + 1),
        ...(at > 0 ? { folder: c.path.slice(0, at) } : {}),
        href,
      }
    }
    case 'card':
      return { icon: 'boards', name: c.title || t('conversations.changes.card', { id: c.card }), href }
    case 'board':
      return { icon: 'boards', name: c.name, href }
    case 'app':
      return { icon: 'apps', name: c.name, href }
    case 'record':
      return {
        icon: 'apps',
        name: c.appName
          ? t('conversations.changes.record', { id: c.record, app: c.appName })
          : t('conversations.changes.recordBare', { id: c.record }),
        href: c.change === 'deleted' ? undefined : linkOf(workspace, c),
      }
  }
}

function linkOf(workspace: number, c: Changed): string {
  switch (c.kind) {
    case 'doc':
      return routePath({ workspace, section: 'knowledge', item: documentItem(c.space, c.path) })
    case 'card':
      return routePath({ workspace, section: 'boards', item: boardItem(c.space, c.board, c.card) })
    case 'board':
      return routePath({ workspace, section: 'boards', item: boardItem(c.space, c.board) })
    case 'app':
    case 'record':
      return appPath(workspace, c.space, c.app)
  }
}

export function TurnChanges({ changes, workspace }: { changes: Changed[]; workspace: number }) {
  const t = useT()
  return (
    <Disclosure
      className="ui-chat-changes"
      opensByItself
      icon={<Icon name="edit" size={16} />}
      summary={t('conversations.changes.title', { count: changes.length })}
    >
      <ul className="ui-chat-changes-list">
        {changes.map((c) => {
          const row = rowOf(t, workspace, c)
          return (
            <li key={changeKey(c)} className="ui-chat-changes-row">
              <Icon name={row.icon} size={16} className="ui-chat-changes-icon" />
              <span className="ui-chat-changes-name">
                {row.href ? (
                  <Link className="ui-chat-tool-link" href={row.href}>
                    {row.name}
                  </Link>
                ) : (
                  row.name
                )}
                {row.folder && <span className="ui-chat-changes-folder">{row.folder}</span>}
              </span>
              {row.href && <OpenBesideButton href={row.href} name={row.name} />}
              <Badge tone={TONES[c.change]}>{t(`conversations.changes.${c.change}`)}</Badge>
            </li>
          )
        })}
      </ul>
    </Disclosure>
  )
}
