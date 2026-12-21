import { type FormEvent, useEffect, useId, useRef, useState } from 'react'
import {
  ApiError,
  api,
  type SpaceRetentionPreview,
  type SpaceRetention as SpaceRetentionReply,
  spaceRetentionPath,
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
import './SpaceRetention.css'
import { Alert, FormError, Loading, Section, useAction } from './parts'
import { useReauth } from './useReauth'
import { useSpaceHolds } from './useSpaceHolds'

const MAX_DAYS = 36500
const NEEDS_PREVIEW = 'space_retention_confirmation_required'
const CHANGED = 'space_retention_changed'
const SPACE_CHANGED = 'space_retention_space_changed'

type Mode = 'days' | 'server'
type Previewed = { days: number; preview: SpaceRetentionPreview }

export const longestDays = (server: number | null) => (server === null ? MAX_DAYS : Math.min(MAX_DAYS, server - 1))

export const needsPreview = (effective: number | null, days: number) => effective === null || days < effective

export function SpaceRetention({ workspace, space, name }: { workspace: number; space: number; name: string }) {
  const t = useT()
  const [changing, setChanging] = useState(false)
  const current = useLoad(() => api<SpaceRetentionReply>(spaceRetentionPath(workspace, space)), [workspace, space])
  const count = useSpaceHolds(workspace, space)
  const held = count === null ? null : count > 0
  const setting = current.data

  return (
    <Section title={t('settings.spaces.retention.title')} help={t('settings.spaces.retention.help')} level={3}>
      <Alert error={current.error} />
      {setting === undefined && !current.error && <Loading lines={3} />}
      {setting && (
        <>
          <Facts setting={setting} held={held} />
          <div className="settings-actions">
            <Button onClick={() => setChanging(true)}>{t('settings.spaces.retention.change')}</Button>
          </div>
        </>
      )}
      {setting && changing && (
        <ChangeDialog
          workspace={workspace}
          space={space}
          name={name}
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
    <>{days === null ? t('settings.spaces.retention.forever') : t('settings.spaces.retention.days', { count: days })}</>
  )
}

function Facts({ setting, held }: { setting: SpaceRetentionReply; held: boolean | null }) {
  const t = useT()
  const f = useFormat()
  const unused =
    setting.keep_days !== null && setting.server_keep_days !== null && setting.keep_days >= setting.server_keep_days
  const when = setting.updated_at === null ? '' : f.dateTime(setting.updated_at)
  return (
    <>
      <dl className="space-retention-facts">
        <dt>{t('settings.spaces.retention.server')}</dt>
        <dd>
          {setting.server_keep_days === null ? (
            t('settings.spaces.retention.serverOff')
          ) : (
            <Days days={setting.server_keep_days} />
          )}
        </dd>
        <dt>{t('settings.spaces.retention.own')}</dt>
        <dd>
          {setting.keep_days === null ? t('settings.spaces.retention.follows') : <Days days={setting.keep_days} />}
        </dd>
        <dt>{t('settings.spaces.retention.applies')}</dt>
        <dd>
          <Days days={setting.effective_keep_days} />
          {held && <span className="space-retention-held">{t('settings.spaces.retention.heldNow')}</span>}
        </dd>
      </dl>
      {unused && <Notice tone="neutral">{t('settings.spaces.retention.unused')}</Notice>}
      {setting.updated_at !== null && (
        <p className="settings-muted">
          {setting.keep_days === null
            ? setting.updated_by
              ? t('settings.spaces.retention.clearedBy', { date: when, name: setting.updated_by.name })
              : t('settings.spaces.retention.cleared', { date: when })
            : t('settings.spaces.retention.setBy', {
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
  space,
  name,
  setting,
  held,
  onStale,
  onClose,
  onDone,
}: {
  workspace: number
  space: number
  name: string
  setting: SpaceRetentionReply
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
  const canShorten = longest >= 1
  const [mode, setMode] = useState<Mode>(canShorten ? 'days' : 'server')
  const [text, setText] = useState(setting.keep_days === null ? '' : String(setting.keep_days))
  const [previewed, setPreviewed] = useState<Previewed | null>(null)
  const [refreshed, setRefreshed] = useState(false)
  const previewRef = useRef<HTMLElement>(null)
  const url = spaceRetentionPath(workspace, space)

  useEffect(() => {
    if (previewed) previewRef.current?.focus()
  }, [previewed])

  const parsed = /^\d{1,6}$/.test(text.trim()) ? Number(text.trim()) : Number.NaN
  const valid = parsed >= 1 && parsed <= longest
  const days = mode === 'days' ? parsed : null
  const asks = mode === 'days' && valid && needsPreview(setting.effective_keep_days, parsed)
  const current = asks && previewed?.days === parsed ? previewed : null
  const unchanged = mode === 'days' ? valid && parsed === setting.keep_days : setting.keep_days === null
  const wantsDays = mode === 'days' && !valid

  const preview = async (asked: number) => {
    const got = await api<SpaceRetentionPreview>(`${url}/preview`, {
      method: 'POST',
      body: { space_generation: setting.space_generation, keep_days: asked },
    })
    setPreviewed({ days: asked, preview: got })
    return got
  }
  const runPreview = async () => {
    setRefreshed(false)
    await action.run(() => preview(parsed))
  }
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (unchanged || wantsDays || !reauth.ready || (asks && !current)) return
    const body = {
      space_generation: setting.space_generation,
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
          setPreviewed(null)
          onStale()
        } else if (error instanceof ApiError && error.code === SPACE_CHANGED) {
          toast({ message: t('errors.space_retention_space_changed'), tone: 'danger' })
          onClose()
        }
        throw error
      }
    })
    if (saved) {
      toast({ message: t('settings.spaces.retention.saved'), tone: 'success' })
      onDone()
    }
  }

  const final = mode === 'server' || (valid && (!asks || current !== null))
  return (
    <Dialog
      open
      onClose={action.busy ? () => {} : onClose}
      title={t('settings.spaces.retention.dialogTitle', { name })}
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
              {asks ? t('settings.spaces.retention.confirmShorten') : t('settings.spaces.retention.save')}
            </Button>
          ) : (
            <Button variant="primary" loading={action.busy} disabled={!valid} onClick={runPreview}>
              {t('settings.spaces.retention.preview')}
            </Button>
          )}
        </>
      }
    >
      <form id={formId} className="settings-form" onSubmit={submit}>
        <Facts setting={setting} held={held} />
        <Field label={t('settings.spaces.retention.mode')}>
          <Select
            value={mode}
            onChange={(e) => {
              setMode(e.target.value === 'days' ? 'days' : 'server')
              setPreviewed(null)
            }}
          >
            <option value="server">{t('settings.spaces.retention.modeServer')}</option>
            {canShorten && <option value="days">{t('settings.spaces.retention.modeDays')}</option>}
          </Select>
        </Field>
        {!canShorten && <Notice tone="neutral">{t('settings.spaces.retention.noRoom')}</Notice>}
        {mode === 'days' && (
          <Field
            label={t('settings.spaces.retention.daysLabel')}
            hint={
              setting.server_keep_days === null
                ? t('settings.spaces.retention.daysHintOff', { max: MAX_DAYS })
                : t('settings.spaces.retention.daysHint', { max: longest })
            }
            error={text !== '' && !valid ? t('errors.space_retention_keep') : undefined}
            required
          >
            <Input
              type="text"
              inputMode="numeric"
              value={text}
              onChange={(e) => {
                setText(e.target.value)
                setPreviewed(null)
              }}
              autoComplete="off"
            />
          </Field>
        )}
        {mode === 'server' && setting.keep_days !== null && (
          <Notice tone="info">{t('settings.spaces.retention.clearNote')}</Notice>
        )}
        <div aria-live="polite">
          {current && (
            <section aria-label={t('settings.spaces.retention.previewTitle')} ref={previewRef} tabIndex={-1}>
              {refreshed && <Notice tone="warning">{t('settings.spaces.retention.grown')}</Notice>}
              <p>
                {current.preview.receipt.count === 0
                  ? t('settings.spaces.retention.previewNothing')
                  : t('settings.spaces.retention.previewSome', { count: current.preview.receipt.count })}
              </p>
              <p className="settings-muted">
                {held === null
                  ? t('settings.spaces.retention.previewUnknown')
                  : held
                    ? t('settings.spaces.retention.previewHeld')
                    : t('settings.spaces.retention.previewBound')}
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
