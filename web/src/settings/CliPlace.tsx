import type { CliAccount, ComputerNode } from '../api'
import { useT } from '../i18n'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { Select } from '../ui/Select'
import './CliPlace.css'
import { useComputersHere } from './hereComputer'

export type Place =
  | { kind: 'server' }
  | { kind: 'computer'; id: number; name: string; online: boolean }
  | { kind: 'gone'; id: number }

export const SERVER_PLACE: Place = { kind: 'server' }

export function accountPlace(a: CliAccount): Place {
  if (a.node_id === null) return SERVER_PLACE
  if (!a.node_name) return { kind: 'gone', id: a.node_id }
  return { kind: 'computer', id: a.node_id, name: a.node_name, online: a.node_online }
}

export const placeNodeId = (p: Place): number | null => (p.kind === 'server' ? null : p.id)

export const eligibleComputers = (nodes: ComputerNode[]) => nodes.filter((n) => n.confirmed && n.workspaces.length > 0)

const SERVER = 'server'
const GONE = 'gone'

export function RunsOn({
  name,
  place,
  computers,
  disabled,
  quiet = false,
  onChange,
}: {
  name: string
  place: Place
  computers: ComputerNode[]
  disabled?: boolean
  quiet?: boolean
  onChange: (next: Place) => void
}) {
  const t = useT()
  const options = new Map<number, string>(computers.map((c) => [c.id, c.name]))
  if (place.kind === 'computer') options.set(place.id, place.name)
  const listed = useComputersHere([...options].map(([id, name]) => ({ id, name })))
  const selected = place.kind === 'server' ? SERVER : place.kind === 'gone' ? GONE : String(place.id)
  const pick = (raw: string) => {
    const id = Number(raw)
    if (raw === SERVER) onChange(SERVER_PLACE)
    else if (options.has(id)) onChange({ kind: 'computer', id, name: options.get(id) ?? '', online: true })
  }
  return (
    <Field
      label={t('settings.cliAccounts.place.label')}
      hint={quiet ? undefined : t('settings.cliAccounts.place.hint')}
    >
      <Select
        value={selected}
        disabled={disabled}
        aria-label={t('common.labelFor', { label: t('settings.cliAccounts.place.label'), name })}
        onChange={(e) => pick(e.target.value)}
      >
        {place.kind === 'gone' && (
          <option value={GONE} disabled>
            {t('settings.cliAccounts.place.gone')}
          </option>
        )}
        <option value={SERVER}>{t('settings.cliAccounts.place.server')}</option>
        {listed.computers.map((c) => (
          <option key={c.id} value={String(c.id)}>
            {listed.nameOf(c)}
          </option>
        ))}
      </Select>
    </Field>
  )
}

export function PlaceStatus({ place, name, onRefresh }: { place: Place; name: string; onRefresh: () => void }) {
  const t = useT()
  if (place.kind === 'server') return null
  if (place.kind === 'gone') return <Notice tone="warning">{t('settings.cliAccounts.place.goneNotice')}</Notice>
  return (
    <div className="cli-place-status">
      <Badge tone={place.online ? 'success' : 'warning'} dot={place.online}>
        {t(place.online ? 'settings.cliAccounts.place.online' : 'settings.cliAccounts.place.offline', {
          name: place.name,
        })}
      </Badge>
      {!place.online && (
        <>
          <span className="settings-muted">{t('settings.cliAccounts.place.offlineHelp', { name: place.name })}</span>
          <Button
            size="sm"
            variant="ghost"
            aria-label={t('common.labelFor', { label: t('settings.cliAccounts.place.refresh'), name })}
            onClick={onRefresh}
          >
            {t('settings.cliAccounts.place.refresh')}
          </Button>
        </>
      )}
    </div>
  )
}
