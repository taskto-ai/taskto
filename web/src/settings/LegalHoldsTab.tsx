import { type FormEvent, useId, useState } from 'react'
import {
  type AgentPolicySpaces,
  ApiError,
  agentPolicyPath,
  api,
  type LegalHold,
  type LegalHoldList,
  type LegalHoldReleasePreview,
  legalHoldsPath,
} from '../api'
import { type Format, type T, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { EmptyState } from '../ui/EmptyState'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Select } from '../ui/Select'
import { type Column, Table } from '../ui/Table'
import { toast } from '../ui/Toast'
import './LegalHolds.css'
import { Alert, FormError, Loading, Section, SettingsTab, useAction } from './parts'
import { useReauth } from './useReauth'

type Choice = AgentPolicySpaces['spaces'][number]

const MAX_LABEL = 80
const NEEDS_PREVIEW = 'legal_hold_release_confirmation_required'
const ALREADY_RELEASED = 'legal_hold_released'

const utc = (local: string) => {
  const date = new Date(local)
  return Number.isNaN(date.getTime()) ? null : date.toISOString()
}

function targetOf(t: T, f: Format, hold: LegalHold, spaces: Choice[] | undefined) {
  if (hold.kind === 'space') {
    const id = hold.space_id ?? 0
    if (spaces === undefined) return t('settings.legalHolds.spaceUnknown', { id })
    const found = spaces.find((s) => s.id === hold.space_id && s.generation === hold.space_generation)
    return found ? found.name : t('settings.legalHolds.spaceGone', { id })
  }
  const from = f.dateTime(hold.from ?? '')
  return hold.to
    ? t('settings.legalHolds.rangeBetween', { from, to: f.dateTime(hold.to) })
    : t('settings.legalHolds.rangeFrom', { from })
}

export function LegalHoldsTab({ workspace }: { workspace: number }) {
  const t = useT()
  const f = useFormat()
  const holds = useLoad(() => api<LegalHoldList>(legalHoldsPath(workspace)).then((r) => r.holds), [workspace])
  const choices = useLoad(
    () => api<AgentPolicySpaces>(`${agentPolicyPath(workspace)}/spaces`).then((r) => r.spaces),
    [workspace],
  )
  const [placing, setPlacing] = useState(false)
  const [releasing, setReleasing] = useState<LegalHold | null>(null)
  const inForce = holds.data?.filter((h) => h.released_at === null)
  const released = holds.data?.filter((h) => h.released_at !== null)

  return (
    <SettingsTab
      title={t('settings.legalHolds.title')}
      help={t('settings.legalHolds.help')}
      actions={
        <Button variant="primary" icon="plus" onClick={() => setPlacing(true)} disabled={holds.data === undefined}>
          {t('settings.legalHolds.place')}
        </Button>
      }
    >
      <Notice tone="info">{t('settings.legalHolds.scope')}</Notice>
      <Alert error={holds.error} />
      <Alert error={choices.error} />
      {holds.data === undefined && !holds.error && <Loading lines={4} />}
      {inForce && released && (
        <>
          <Section title={t('settings.legalHolds.inForce', { count: inForce.length })} level={3}>
            {inForce.length === 0 ? (
              <EmptyState title={t('settings.legalHolds.noneInForce')}>
                {t('settings.legalHolds.noneInForceBody')}
              </EmptyState>
            ) : (
              <HoldTable
                caption={t('settings.legalHolds.inForceCaption')}
                rows={inForce}
                spaces={choices.data}
                onRelease={setReleasing}
              />
            )}
          </Section>
          {released.length > 0 && (
            <Section title={t('settings.legalHolds.releasedTitle', { count: released.length })} level={3}>
              <HoldTable caption={t('settings.legalHolds.releasedCaption')} rows={released} spaces={choices.data} />
            </Section>
          )}
        </>
      )}
      {placing && (
        <PlaceDialog
          workspace={workspace}
          spaces={choices.data}
          onClose={() => setPlacing(false)}
          onDone={() => {
            setPlacing(false)
            holds.reload()
          }}
        />
      )}
      {releasing && (
        <ReleaseDialog
          workspace={workspace}
          hold={releasing}
          target={targetOf(t, f, releasing, choices.data)}
          onClose={() => setReleasing(null)}
          onDone={() => {
            setReleasing(null)
            holds.reload()
          }}
        />
      )}
    </SettingsTab>
  )
}

function Person({ person }: { person: LegalHold['placed_by'] }) {
  const t = useT()
  return <>{person ? person.name : t('common.deletedUser')}</>
}

function HoldTable({
  caption,
  rows,
  spaces,
  onRelease,
}: {
  caption: string
  rows: LegalHold[]
  spaces: Choice[] | undefined
  onRelease?: (hold: LegalHold) => void
}) {
  const t = useT()
  const f = useFormat()
  const columns: Column<LegalHold>[] = [
    {
      key: 'target',
      header: t('settings.legalHolds.target'),
      rowHeader: true,
      cell: (h) => (
        <span className="legal-holds-target">
          <Badge tone="neutral">
            {h.kind === 'space' ? t('settings.legalHolds.kindSpace') : t('settings.legalHolds.kindRange')}
          </Badge>
          <span>{targetOf(t, f, h, spaces)}</span>
        </span>
      ),
    },
    {
      key: 'label',
      header: t('settings.legalHolds.label'),
      cell: (h) =>
        h.label === '' ? <span className="legal-holds-muted">{t('settings.legalHolds.noLabel')}</span> : h.label,
    },
    {
      key: 'placed',
      header: t('settings.legalHolds.placed'),
      cell: (h) => (
        <span className="legal-holds-stack">
          <span>{f.dateTime(h.placed_at)}</span>
          <span className="legal-holds-muted">
            {t('settings.legalHolds.by')} <Person person={h.placed_by} />
          </span>
        </span>
      ),
    },
  ]
  if (onRelease) {
    columns.push({
      key: 'actions',
      header: t('settings.legalHolds.actions'),
      hiddenHeader: true,
      cell: (h) => (
        <Button
          size="sm"
          aria-label={t('settings.legalHolds.releaseNamed', { target: targetOf(t, f, h, spaces) })}
          onClick={() => onRelease(h)}
        >
          {t('settings.legalHolds.release')}
        </Button>
      ),
    })
  } else {
    columns.push({
      key: 'released',
      header: t('settings.legalHolds.releasedAt'),
      cell: (h) => (
        <span className="legal-holds-stack">
          <span>{f.dateTime(h.released_at ?? '')}</span>
          <span className="legal-holds-muted">
            {t('settings.legalHolds.by')} <Person person={h.released_by} />
          </span>
        </span>
      ),
    })
  }
  return <Table<LegalHold> caption={caption} rows={rows} rowKey={(h) => h.id} columns={columns} />
}

function PlaceDialog({
  workspace,
  spaces,
  onClose,
  onDone,
}: {
  workspace: number
  spaces: Choice[] | undefined
  onClose: () => void
  onDone: () => void
}) {
  const t = useT()
  const formId = useId()
  const reauth = useReauth()
  const action = useAction()
  const [kind, setKind] = useState<'space' | 'audit_range'>('space')
  const [space, setSpace] = useState('')
  const [from, setFrom] = useState('')
  const [to, setTo] = useState('')
  const [endIncomplete, setEndIncomplete] = useState(false)
  const [label, setLabel] = useState('')
  const chosen = spaces?.find((s) => String(s.id) === space)
  const start = utc(from)
  const end = to === '' ? undefined : utc(to)
  const rangeOk = start !== null && end !== null && !endIncomplete && (end === undefined || end > start)
  const targetOk = kind === 'space' ? chosen !== undefined : rangeOk
  const ready = targetOk && reauth.ready && label.length <= MAX_LABEL

  const close = () => {
    reauth.clear()
    onClose()
  }
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (!ready) return
    const target =
      kind === 'space'
        ? { kind, space_id: chosen?.id, space_generation: chosen?.generation }
        : { kind, from: start, ...(end ? { to: end } : {}) }
    const body = { ...target, label: label.trim(), ...reauth.take() }
    if (await action.run(() => api(legalHoldsPath(workspace), { method: 'POST', body }))) {
      toast({ message: t('settings.legalHolds.placedToast'), tone: 'success' })
      onDone()
    }
  }

  return (
    <Dialog
      open
      onClose={action.busy ? () => {} : close}
      title={t('settings.legalHolds.placeTitle')}
      actions={
        <>
          <Button onClick={close} disabled={action.busy}>
            {t('common.cancel')}
          </Button>
          <Button type="submit" form={formId} variant="primary" loading={action.busy} disabled={!ready}>
            {t('settings.legalHolds.placeConfirm')}
          </Button>
        </>
      }
    >
      <form id={formId} className="settings-form" onSubmit={submit}>
        <Notice tone="warning">{t('settings.legalHolds.placeWarning')}</Notice>
        <Field label={t('settings.legalHolds.holdKind')} required>
          <Select value={kind} onChange={(e) => setKind(e.target.value === 'space' ? 'space' : 'audit_range')}>
            <option value="space">{t('settings.legalHolds.kindSpace')}</option>
            <option value="audit_range">{t('settings.legalHolds.kindRange')}</option>
          </Select>
        </Field>
        {kind === 'space' ? (
          <Field label={t('settings.legalHolds.space')} hint={t('settings.legalHolds.spaceHint')} required>
            <Select value={space} onChange={(e) => setSpace(e.target.value)} disabled={spaces === undefined}>
              <option value="">{t('settings.legalHolds.chooseSpace')}</option>
              {spaces?.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.name}
                </option>
              ))}
            </Select>
          </Field>
        ) : (
          <>
            <Field label={t('settings.legalHolds.from')} hint={t('settings.legalHolds.fromHint')} required>
              <Input type="datetime-local" value={from} onChange={(e) => setFrom(e.target.value)} />
            </Field>
            <Field label={t('settings.legalHolds.to')} hint={t('settings.legalHolds.toHint')}>
              <Input
                type="datetime-local"
                value={to}
                min={from || undefined}
                onChange={(e) => setTo(e.target.value)}
                onInput={(e) => setEndIncomplete(e.currentTarget.validity.badInput)}
              />
            </Field>
            {endIncomplete && <Notice tone="danger">{t('settings.legalHolds.toIncomplete')}</Notice>}
            {start !== null && end !== undefined && end !== null && end <= start && (
              <Notice tone="danger">{t('errors.legal_hold_range')}</Notice>
            )}
          </>
        )}
        <Field label={t('settings.legalHolds.label')} hint={t('settings.legalHolds.labelHint', { max: MAX_LABEL })}>
          <Input value={label} onChange={(e) => setLabel(e.target.value)} maxLength={MAX_LABEL} autoComplete="off" />
        </Field>
        {reauth.fields}
        <FormError error={action.error} code={action.code} />
      </form>
    </Dialog>
  )
}

function Counts({ hold, counts }: { hold: LegalHold; counts: LegalHoldReleasePreview['receipt']['counts'] }) {
  const t = useT()
  const audit = t('settings.legalHolds.countAudit', { count: counts.audit_events })
  const lines =
    hold.kind === 'space'
      ? [
          t('settings.legalHolds.countRecords', { count: counts.deleted_records }),
          t('settings.legalHolds.countHistory', { count: counts.history_rows }),
          t('settings.legalHolds.countCopies', { count: counts.publication_copies }),
          ...(counts.audit_events > 0 ? [audit] : []),
        ]
      : [audit]
  return (
    <ul className="settings-list legal-holds-counts">
      {lines.map((line) => (
        <li key={line}>{line}</li>
      ))}
    </ul>
  )
}

function ReleaseDialog({
  workspace,
  hold,
  target,
  onClose,
  onDone,
}: {
  workspace: number
  hold: LegalHold
  target: string
  onClose: () => void
  onDone: () => void
}) {
  const t = useT()
  const formId = useId()
  const reauth = useReauth()
  const action = useAction()
  const base = `${legalHoldsPath(workspace)}/${hold.id}`
  const preview = useLoad(
    () => api<LegalHoldReleasePreview>(`${base}/release-preview`, { method: 'POST', body: {} }),
    [base],
  )
  const receipt = preview.data?.receipt
  const total = receipt
    ? receipt.counts.audit_events +
      receipt.counts.deleted_records +
      receipt.counts.history_rows +
      receipt.counts.publication_copies
    : 0
  const ready = receipt !== undefined && !preview.loading && reauth.ready

  const close = () => {
    reauth.clear()
    onClose()
  }
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (!ready) return
    const body = { receipt, shown: receipt.counts, ...reauth.take() }
    let already = false
    const released = await action.run(async () => {
      try {
        await api(`${base}/release`, { method: 'POST', body })
      } catch (error) {
        if (error instanceof ApiError && error.code === ALREADY_RELEASED) {
          already = true
          return
        }
        if (error instanceof ApiError && error.code === NEEDS_PREVIEW) preview.reload()
        throw error
      }
    })
    if (released) {
      toast(
        already
          ? { message: t('errors.legal_hold_released'), tone: 'neutral' }
          : { message: t('settings.legalHolds.releasedToast'), tone: 'success' },
      )
      onDone()
    }
  }

  return (
    <Dialog
      open
      onClose={action.busy ? () => {} : close}
      title={t('settings.legalHolds.releaseTitle', { target })}
      actions={
        <>
          <Button onClick={close} disabled={action.busy}>
            {t('common.cancel')}
          </Button>
          <Button type="submit" form={formId} variant="danger" loading={action.busy} disabled={!ready}>
            {t('settings.legalHolds.releaseConfirm')}
          </Button>
        </>
      }
    >
      <form id={formId} className="settings-form" onSubmit={submit}>
        <Alert error={preview.error} />
        {receipt === undefined && !preview.error && <Loading lines={2} />}
        {receipt && (
          <section aria-label={t('settings.legalHolds.previewTitle')} aria-live="polite">
            <p>{total === 0 ? t('settings.legalHolds.previewNothing') : t('settings.legalHolds.previewSome')}</p>
            {total > 0 && <Counts hold={hold} counts={receipt.counts} />}
            <p className="legal-holds-muted">{t('settings.legalHolds.previewBound')}</p>
          </section>
        )}
        {reauth.fields}
        <FormError error={action.error} code={action.code} />
      </form>
    </Dialog>
  )
}
