import { type FormEvent, type KeyboardEvent, useEffect, useId, useRef, useState } from 'react'
import {
  ApiError,
  type AuditRetentionPreview,
  type AuditRetention as AuditRetentionReply,
  api,
  auditRetentionPath,
  type LegalHoldList,
  legalHoldsPath,
} from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Select } from '../ui/Select'
import { toast } from '../ui/Toast'
import './AuditRetention.css'
import { Alert, FormError, Loading, Section, useAction } from './parts'
import { needsPreview } from './SpaceRetention'
import { useReauth } from './useReauth'

export const MIN_DAYS = 30
export const MAX_DAYS = 36500
const NEEDS_PREVIEW = 'audit_retention_confirmation_required'
const CHANGED = 'audit_retention_changed'

type Mode = 'days' | 'server'
type Previewed = { days: number; preview: AuditRetentionPreview }

export const longestDays = (server: number | null) => (server === null ? MAX_DAYS : Math.min(MAX_DAYS, server - 1))

function useAuditHolds(workspace: number) {
  const holds = useLoad(
    () => api<LegalHoldList>(`${legalHoldsPath(workspace)}?state=in_force`).then((r) => r.holds),
    [workspace],
  )
  if (holds.data === undefined) return null
  return holds.data.some((h) => h.kind === 'audit_range')
}

export function AuditRetention({ workspace }: { workspace: number }) {
  const t = useT()
  const [changing, setChanging] = useState(false)
  const current = useLoad(() => api<AuditRetentionReply>(auditRetentionPath(workspace)), [workspace])
  const held = useAuditHolds(workspace)
  const setting = current.data

  return (
    <Section title={t('settings.audit.retention.title')} help={t('settings.audit.retention.help')} level={3}>
      <Alert error={current.error} />
      {setting === undefined && !current.error && <Loading lines={3} />}
      {setting && (
        <>
          <Facts setting={setting} held={held} />
          <div className="settings-actions">
            <Button onClick={() => setChanging(true)}>{t('settings.audit.retention.change')}</Button>
          </div>
        </>
      )}
      {setting && changing && (
        <ChangeDialog
          workspace={workspace}
          setting={setting}
          held={held}
          onStale={current.reload}
          onClose={() => setChanging(false)}
          onDone={() => {
            setChanging(false)
            current.reload()
          }}
        />
      )}
    </Section>
  )
}

function Days({ days }: { days: number | null }) {
  const t = useT()
  return (
    <>{days === null ? t('settings.audit.retention.forever') : t('settings.audit.retention.days', { count: days })}</>
  )
}

function Facts({ setting, held }: { setting: AuditRetentionReply; held: boolean | null }) {
  const t = useT()
  const f = useFormat()
  const unused =
    setting.keep_days !== null && setting.server_keep_days !== null && setting.keep_days >= setting.server_keep_days
  const when = setting.updated_at === null ? '' : f.dateTime(setting.updated_at)
  return (
    <>
      <dl className="audit-retention-facts">
        <dt>{t('settings.audit.retention.server')}</dt>
        <dd>
          {setting.server_keep_days === null ? (
            t('settings.audit.retention.serverOff')
          ) : (
            <Days days={setting.server_keep_days} />
          )}
        </dd>
        <dt>{t('settings.audit.retention.own')}</dt>
        <dd>
          {setting.keep_days === null ? t('settings.audit.retention.follows') : <Days days={setting.keep_days} />}
        </dd>
        <dt>{t('settings.audit.retention.applies')}</dt>
        <dd>
          <Days days={setting.effective_keep_days} />
        </dd>
      </dl>
      <p className="settings-muted">{t('settings.audit.retention.kept')}</p>
      {held && (
        <Notice tone="warning" title={t('settings.audit.retention.heldTitle')}>
          {t('settings.audit.retention.heldNow')}
        </Notice>
      )}
      {unused && <Notice tone="neutral">{t('settings.audit.retention.unused')}</Notice>}
      {setting.updated_at !== null && (
        <p className="settings-muted">
          {setting.keep_days === null
            ? setting.updated_by
              ? t('settings.audit.retention.clearedBy', { date: when, name: setting.updated_by.name })
              : t('settings.audit.retention.cleared', { date: when })
            : t('settings.audit.retention.setBy', {
                date: when,
                name: setting.updated_by ? setting.updated_by.name : t('common.deletedUser'),
              })}
        </p>
      )}
    </>
  )
}

function ChangeDialog({
  workspace,
  setting,
  held,
  onStale,
  onClose,
  onDone,
}: {
  workspace: number
  setting: AuditRetentionReply
  held: boolean | null
  onStale: () => void
  onClose: () => void
  onDone: () => void
}) {
  const t = useT()
  const formId = useId()
  const reauth = useReauth()
  const action = useAction()
  const longest = longestDays(setting.server_keep_days)
  const canShorten = longest >= MIN_DAYS
  const [mode, setMode] = useState<Mode>(canShorten ? 'days' : 'server')
  const [text, setText] = useState(setting.keep_days === null ? '' : String(setting.keep_days))
  const [previewed, setPreviewed] = useState<Previewed | null>(null)
  const [refreshed, setRefreshed] = useState(false)
  const previewRef = useRef<HTMLElement>(null)
  const url = auditRetentionPath(workspace)

  useEffect(() => {
    if (previewed) previewRef.current?.focus()
  }, [previewed])

  const parsed = /^\d{1,6}$/.test(text.trim()) ? Number(text.trim()) : Number.NaN
  const valid = parsed >= MIN_DAYS && parsed <= longest
  const days = mode === 'days' ? parsed : null
  const asks = mode === 'days' && valid && needsPreview(setting.effective_keep_days, parsed)
  const current = asks && previewed?.days === parsed ? previewed : null
  const unchanged = mode === 'days' ? valid && parsed === setting.keep_days : setting.keep_days === null
  const wantsDays = mode === 'days' && !valid
  const below = Number.isInteger(parsed) && parsed < MIN_DAYS
  const notShorter = Number.isInteger(parsed) && parsed >= MIN_DAYS && parsed <= MAX_DAYS && parsed > longest

  const preview = async (asked: number) => {
    const got = await api<AuditRetentionPreview>(`${url}/preview`, { method: 'POST', body: { keep_days: asked } })
    setPreviewed({ days: asked, preview: got })
    return got
  }
  const dropPreview = () => {
    setPreviewed(null)
    reauth.clear()
  }
  const runPreview = async () => {
    setRefreshed(false)
    await action.run(() => preview(parsed))
  }
  const previewOnEnter = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key !== 'Enter' || !asks || current || action.busy) return
    e.preventDefault()
    if (valid) void runPreview()
  }
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (unchanged || wantsDays || !reauth.ready || (asks && !current)) return
    const body = {
      keep_days: days,
      version: setting.version,
      ...(current ? { receipt: current.preview.receipt } : {}),
      ...reauth.take(),
    }
    const saved = await action.run(async () => {
      try {
        await api(url, { method: 'PUT', body })
      } catch (error) {
        if (error instanceof ApiError && error.code === NEEDS_PREVIEW && days !== null) {
          await preview(days)
          setRefreshed(true)
        } else if (error instanceof ApiError && error.code === CHANGED) {
          dropPreview()
          onStale()
        }
        throw error
      }
    })
    if (saved) {
      toast({ message: t('settings.audit.retention.saved'), tone: 'success' })
      onDone()
    }
  }

  const final = mode === 'server' || (valid && (!asks || current !== null))
  return (
    <Dialog
      open
      onClose={action.busy ? () => {} : onClose}
      title={t('settings.audit.retention.dialogTitle')}
      actions={
        <>
          <Button onClick={onClose} disabled={action.busy}>
            {t('common.cancel')}
          </Button>
          {final ? (
            <Button
              type="submit"
              form={formId}
              variant={asks ? 'danger' : 'primary'}
              loading={action.busy}
              disabled={unchanged || wantsDays || !reauth.ready}
            >
              {asks ? t('settings.audit.retention.confirmShorten') : t('settings.audit.retention.save')}
            </Button>
          ) : (
            <Button variant="primary" loading={action.busy} disabled={!valid} onClick={runPreview}>
              {t('settings.audit.retention.preview')}
            </Button>
          )}
        </>
      }
    >
      <form id={formId} className="settings-form" onSubmit={submit}>
        <Facts setting={setting} held={held} />
        <Field label={t('settings.audit.retention.mode')}>
          <Select
            value={mode}
            onChange={(e) => {
              setMode(e.target.value === 'days' ? 'days' : 'server')
              dropPreview()
            }}
          >
            <option value="server">{t('settings.audit.retention.modeServer')}</option>
            {canShorten && <option value="days">{t('settings.audit.retention.modeDays')}</option>}
          </Select>
        </Field>
        {!canShorten && <Notice tone="neutral">{t('settings.audit.retention.noRoom', { min: MIN_DAYS })}</Notice>}
        {mode === 'days' && (
          <Field
            label={t('settings.audit.retention.daysLabel')}
            hint={
              setting.server_keep_days === null
                ? t('settings.audit.retention.daysHintOff', { min: MIN_DAYS, max: MAX_DAYS })
                : t('settings.audit.retention.daysHint', { min: MIN_DAYS, max: longest })
            }
            error={
              text !== '' && !valid
                ? below
                  ? t('errors.audit_retention_floor')
                  : notShorter
                    ? t('errors.audit_retention_not_shorter')
                    : t('errors.audit_retention_keep')
                : undefined
            }
            required
          >
            <Input
              type="text"
              inputMode="numeric"
              value={text}
              onChange={(e) => {
                setText(e.target.value)
                dropPreview()
              }}
              onKeyDown={previewOnEnter}
              autoComplete="off"
            />
          </Field>
        )}
        {mode === 'server' && setting.keep_days !== null && (
          <Notice tone="info">{t('settings.audit.retention.clearNote')}</Notice>
        )}
        <div aria-live="polite">
          {current && (
            <section aria-label={t('settings.audit.retention.previewTitle')} ref={previewRef} tabIndex={-1}>
              {refreshed && <Notice tone="warning">{t('settings.audit.retention.grown')}</Notice>}
              <p>
                {current.preview.receipt.count === 0
                  ? t('settings.audit.retention.previewNothing')
                  : t('settings.audit.retention.previewSome', { count: current.preview.receipt.count })}
              </p>
              <p className="settings-muted">
                {held === null
                  ? t('settings.audit.retention.previewUnknown')
                  : held
                    ? t('settings.audit.retention.previewHeld')
                    : t('settings.audit.retention.previewBound')}
              </p>
            </section>
          )}
        </div>
        {final && !unchanged && !wantsDays && reauth.fields}
        <FormError error={action.error} code={action.code} />
      </form>
    </Dialog>
  )
}
