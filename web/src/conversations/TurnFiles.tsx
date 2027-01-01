import type { Space } from '../api'
import { OpenBesideButton } from '../desk/OpenBesideButton'
import { isPersonalPath } from '../files/personalPaths'
import { has, type Key, type T, useFormat, useT } from '../i18n'
import { secretText } from '../knowledge/secretFindings'
import { documentItem, Link, routePath } from '../router'
import { Badge, type BadgeTone } from '../ui/Badge'
import { Details } from '../ui/Details'
import { Disclosure } from '../ui/Disclosure'
import { Icon } from '../ui/Icon'
import { type FileOutcome, type FilesChange, type FilesSkip, MAX_SECRET_FINDINGS, type TurnFiles } from './cliFiles'

const TONES: Record<FileOutcome, BadgeTone> = {
  saved: 'success',
  deleted: 'neutral',
  moved: 'neutral',
  copied: 'warning',
  kept: 'neutral',
  restored: 'success',
  refused: 'danger',
}

const LINKED: ReadonlySet<FileOutcome> = new Set(['saved', 'moved', 'copied', 'restored', 'kept'])

const SAVED: ReadonlySet<FileOutcome> = new Set(['saved', 'deleted', 'moved', 'copied', 'restored'])

const MAX_SAID = 3

type Row = {
  key: string
  name: string
  where: string[]
  href?: string
  tone: BadgeTone
  badge: string
  note?: string
  warnings?: string[]
}

const nameOf = (p: string) => {
  const trimmed = p.replace(/\/+$/, '')
  return trimmed.slice(trimmed.lastIndexOf('/') + 1) || p
}

const folderOf = (p: string) => (p.includes('/') ? p.slice(0, p.lastIndexOf('/')) : '')

function spaceName(t: T, spaces: ReadonlyMap<number, Space> | undefined, id: number | undefined, path: string): string {
  if (id === undefined || !spaces) return ''
  const space = spaces.get(id)
  if (!space) return t('conversations.files.space')
  return space.kind === 'private'
    ? t(isPersonalPath(path) ? 'files.mine.title' : 'shell.sections.knowledge')
    : space.name
}

function whereOf(t: T, spaces: ReadonlyMap<number, Space> | undefined, id: number | undefined, p: string): string[] {
  return [spaceName(t, spaces, id, p), folderOf(p)].filter(Boolean)
}

export function reasonText(t: T, reason: string | undefined): string {
  const key = `conversations.files.reason.${reason}`
  return reason && has(key) ? t(key as Key) : t('conversations.files.reason.unknown')
}

function unavailableText(t: T, reason: string): string {
  const key = `conversations.files.unavailable.${reason}`
  return has(key) ? t(key as Key) : t('conversations.files.unavailable.unknown')
}

const warned = (c: FilesChange) => c.outcome !== 'refused' && !!c.secretFindings

function warningsOf(t: T, name: string, c: FilesChange): string[] | undefined {
  const [first, ...others] = c.secretFindings ?? []
  if (!warned(c) || !first) return undefined
  return [
    secretText(t, 'errors.upload_secret_warned', name, first),
    ...others.map((found) => secretText(t, 'conversations.files.alsoSecret', name, found)),
    ...(others.length + 1 === MAX_SECRET_FINDINGS ? [t('conversations.files.moreSecrets')] : []),
  ]
}

function refusalText(t: T, name: string, c: FilesChange): string {
  if (c.code === 'doc_kept' && c.to) return t('conversations.files.note.keptAs', { path: c.to })
  const found = c.code === 'upload_secret_found' ? c.secretFindings?.[0] : undefined
  return found ? secretText(t, 'errors.upload_secret_found', name, found) : reasonText(t, c.code)
}

function changeRow(
  t: T,
  workspace: number,
  spaces: ReadonlyMap<number, Space> | undefined,
  c: FilesChange,
  index: number,
): Row {
  const shown = (c.outcome === 'moved' || c.outcome === 'copied' || c.outcome === 'saved') && c.to ? c.to : c.path
  const row: Row = {
    key: `change:${index}`,
    name: nameOf(shown),
    where: whereOf(t, spaces, c.space, shown),
    tone: TONES[c.outcome],
    badge: t(`conversations.files.outcome.${c.outcome}`),
    warnings: warningsOf(t, nameOf(shown), c),
  }
  if (LINKED.has(c.outcome) && c.space !== undefined) {
    row.href = routePath({ workspace, section: 'knowledge', item: documentItem(c.space, shown) })
  }
  switch (c.outcome) {
    case 'moved':
      row.note = t('conversations.files.note.moved', { path: c.path })
      break
    case 'copied':
      row.note = t(c.code === 'doc_kept' ? 'conversations.files.note.keptBeside' : 'conversations.files.note.copied', {
        path: c.path,
      })
      break
    case 'kept':
      row.note = t('conversations.files.note.kept')
      break
    case 'restored':
      row.note = t('conversations.files.note.restored')
      break
    case 'saved':
      if (c.to && c.to !== c.path) row.note = t('conversations.files.note.renamed', { path: c.path })
      break
    case 'refused':
      row.note = refusalText(t, row.name, c)
      break
  }
  return row
}

function skipRow(
  t: T,
  spaces: ReadonlyMap<number, Space> | undefined,
  s: FilesSkip,
  kind: 'skipped' | 'leftOut',
  index: number,
): Row {
  return {
    key: `${kind}:${index}`,
    name: nameOf(s.path),
    where: whereOf(t, spaces, s.space, s.path),
    tone: kind === 'skipped' ? 'danger' : 'neutral',
    badge: t(kind === 'skipped' ? 'conversations.files.outcome.skipped' : 'conversations.files.outcome.leftOut'),
    note: reasonText(t, s.reason),
  }
}

export function filesTitle(t: T, list: (items: readonly string[]) => string, files: TurnFiles): string {
  const saved = files.changes.filter((c) => SAVED.has(c.outcome)).length
  const unsaved = files.changes.length - saved + files.skipped.length
  const secrets = files.changes.filter(warned).length
  const parts = [
    saved > 0 ? t('conversations.files.saved', { count: saved }) : '',
    unsaved > 0 ? t('conversations.files.unsaved', { count: unsaved }) : '',
    secrets > 0 ? t('conversations.files.secrets', { count: secrets }) : '',
    files.leftOut.length > 0 ? t('conversations.files.leftOut', { count: files.leftOut.length }) : '',
  ].filter(Boolean)
  return parts.length > 0 ? list(parts) : t('conversations.files.titleOther')
}

export function TurnFilesLine({
  files,
  workspace,
  spaces,
}: {
  files: TurnFiles
  workspace: number
  spaces?: ReadonlyMap<number, Space>
}) {
  const t = useT()
  const f = useFormat()
  const changes = files.changes.map((c, i) => changeRow(t, workspace, spaces, c, i))
  const skipped = files.skipped.map((s, i) => skipRow(t, spaces, s, 'skipped', i))
  const unsaved = [...changes.filter((_, i) => files.changes[i].outcome === 'refused'), ...skipped]
  const risky = changes.filter((row) => row.warnings)
  const said = new Set([...risky.slice(0, MAX_SAID), ...unsaved.slice(0, MAX_SAID)])
  const rows = [...changes, ...skipped, ...files.leftOut.map((s, i) => skipRow(t, spaces, s, 'leftOut', i))].filter(
    (row) => !said.has(row),
  )
  return (
    <div className="ui-chat-changes">
      <Disclosure
        className="ui-chat-files"
        icon={<Icon name="file" size={16} />}
        summary={filesTitle(t, (items) => f.list(items, 'unit'), files)}
      >
        <p className="ui-chat-files-more">{t('conversations.files.explanation')}</p>
        {files.unavailable.length > 0 && (
          <ul className="ui-chat-files-notes">
            {files.unavailable.map((reason) => (
              <li key={reason}>{unavailableText(t, reason)}</li>
            ))}
          </ul>
        )}
        <Rows rows={rows} />
        {files.more > 0 && <p className="ui-chat-files-more">{t('conversations.files.more', { count: files.more })}</p>}
      </Disclosure>
      <Rows rows={[...said]} />
    </div>
  )
}

function Rows({ rows }: { rows: Row[] }) {
  if (rows.length === 0) return null
  return (
    <ul className="ui-chat-changes-list">
      {rows.map((row) => (
        <li key={row.key} className="ui-chat-changes-row ui-chat-files-row">
          <Icon name="file" size={16} className="ui-chat-changes-icon" />
          <span className="ui-chat-changes-name">
            {row.href ? (
              <Link className="ui-chat-tool-link" href={row.href}>
                {row.name}
              </Link>
            ) : (
              row.name
            )}
            {row.where.length > 0 && <Details className="ui-chat-changes-folder" items={row.where} />}
            {row.note && <span className="ui-chat-files-note">{row.note}</span>}
            {row.warnings?.map((warning) => (
              <span key={warning} className="ui-chat-files-warning">
                {warning}
              </span>
            ))}
          </span>
          {row.href && <OpenBesideButton href={row.href} name={row.name} />}
          <Badge tone={row.tone}>{row.badge}</Badge>
        </li>
      ))}
    </ul>
  )
}
