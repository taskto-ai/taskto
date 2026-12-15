import { type ReactNode, useRef } from 'react'
import { api, type Space, ws } from '../api'
import { useT } from '../i18n'
import { usePageNarrow } from '../media'
import { spaceLabel } from '../spaces'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { SegmentedControl } from '../ui/SegmentedControl'
import { Select } from '../ui/Select'
import './Apps.css'

export type Where = 'private' | 'shared'

export function writableSpaces(spaces: Space[] | undefined) {
  const writable = (spaces ?? []).filter((s) => s.access === 'write' && !s.archived_at)
  return { mine: writable.find((s) => s.kind === 'private'), shared: writable.filter((s) => s.kind === 'shared') }
}

export function writableDestination(spaces: Space[] | undefined, id: number) {
  return spaces?.find((s) => s.id === id && s.access === 'write' && !s.archived_at)
}

export async function checkDestination(workspace: number, id: number) {
  const { spaces } = await api<{ spaces: Space[] }>(`${ws(workspace)}/spaces`)
  return writableDestination(spaces, id)
}

export function AppDestination({ space, loading }: { space: Space | undefined; loading?: boolean }) {
  const t = useT()
  if (loading) return null
  if (!space) return <Notice tone="warning">{t('apps.destinationUnavailable')}</Notice>
  return (
    <div className="apps-destination">
      <p>
        <strong>{t('apps.destination')}</strong> <bdi>{spaceLabel(space)}</bdi>
      </p>
      <p className="apps-note">
        {t(space.kind === 'private' ? 'apps.builder.privateNote' : 'apps.sharedDestinationNote')}
      </p>
    </div>
  )
}

export function WhereChoice({
  spaces,
  where,
  onWhere,
  shared,
  onShared,
  children,
}: {
  spaces: Space[] | undefined
  where: Where
  onWhere: (where: Where) => void
  shared: string
  onShared: (id: string) => void
  children?: ReactNode
}) {
  const t = useT()
  const { mine, shared: sharedSpaces } = writableSpaces(spaces)
  const label = t('apps.builder.where')
  const anyShared = (spaces ?? []).some((s) => s.kind === 'shared' && !s.archived_at)
  const root = useRef<HTMLDivElement>(null)
  const narrow = usePageNarrow(root)
  const choose = (next: Where) => {
    onWhere(next)
    if (next === 'shared' && !shared) onShared(String(sharedSpaces[0]?.id ?? ''))
  }
  const options = [
    { value: 'private' as const, label: t('apps.builder.wherePrivate'), disabled: !mine },
    { value: 'shared' as const, label: t('apps.builder.whereShared'), disabled: sharedSpaces.length === 0 },
  ]
  return (
    <div ref={root} className="apps-where">
      {narrow ? (
        <Field label={label}>
          <Select value={where} onChange={(e) => choose(e.target.value as Where)}>
            {options.map((o) => (
              <option key={o.value} value={o.value} disabled={o.disabled}>
                {o.label}
              </option>
            ))}
          </Select>
        </Field>
      ) : (
        <>
          <span className="apps-where-label" aria-hidden="true">
            {label}
          </span>
          <SegmentedControl<Where> label={label} value={where} onChange={choose} options={options} />
        </>
      )}
      {where === 'shared' && (
        <Field label={t('apps.builder.sharedSpace')}>
          <Select value={shared} onChange={(e) => onShared(e.target.value)} required>
            {sharedSpaces.map((s) => (
              <option key={s.id} value={s.id}>
                {spaceLabel(s)}
              </option>
            ))}
          </Select>
        </Field>
      )}
      <p className="apps-note">{t(where === 'private' ? 'apps.builder.privateNote' : 'apps.builder.sharedNote')}</p>
      {sharedSpaces.length === 0 && spaces && (
        <p className="apps-note">{t(anyShared ? 'apps.builder.noSharedSpaces' : 'apps.builder.noSharedSpaceAtAll')}</p>
      )}
      {children}
    </div>
  )
}
