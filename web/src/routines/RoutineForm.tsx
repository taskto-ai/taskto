import { type FormEvent, useEffect, useMemo, useRef, useState } from 'react'
import { api, errorText, type Routine, ws } from '../api'
import type { ModelProvider } from '../conversations/ModelPicker'
import { type Key, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { useMounted } from '../mounted'
import { Link, routePath, useBeforeLeave } from '../router'
import { sameLogin } from '../session'
import { timeZones } from '../timezone'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { SegmentedControl } from '../ui/SegmentedControl'
import { Select } from '../ui/Select'
import { Textarea } from '../ui/Textarea'
import { bodyFrom, dayIndex, HOURS_MAX, modelKey, NOTIFY_MODES, PROMPT_MAX, type RoutineFields, WEEK } from './fields'

type Props = {
  workspace: number
  initial: RoutineFields
  routineId?: number
  submitLabel: string
  onSaved: (routine: Routine) => void
  onCancel?: () => void
  onDirtyChange?: (dirty: boolean) => void
}

export function RoutineForm({ workspace, initial, routineId, submitLabel, onSaved, onCancel, onDirtyChange }: Props) {
  const t = useT()
  const f = useFormat()
  const mounted = useMounted()
  const [fields, setFields] = useState(initial)
  const incoming = JSON.stringify(bodyFrom(initial))
  const [seen, setSeen] = useState(incoming)
  const [stored, setStored] = useState(incoming)
  const dirty = JSON.stringify(bodyFrom(fields)) !== stored
  if (incoming !== seen) {
    setSeen(incoming)
    if (!dirty) {
      setFields(initial)
      setStored(incoming)
    }
  }
  useEffect(() => onDirtyChange?.(dirty), [dirty, onDirtyChange])
  const [leaveDialog, confirmLeave] = useConfirm()
  const quiet = useRef(false)
  const refusal = useRef<HTMLDivElement>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const models = useLoad(
    () => api<{ providers: ModelProvider[] }>(`${ws(workspace)}/models`).then((r) => r.providers),
    [workspace],
  )
  const zones = useMemo(() => timeZones(fields.zone), [fields.zone])
  const set = (change: Partial<RoutineFields>) => setFields((s) => ({ ...s, ...change }))

  const providers = (models.data ?? []).filter((p) => p.scope !== 'cli' && !p.provider.startsWith('cli-'))
  const known =
    fields.model === '' || providers.some((p) => p.models.some((m) => modelKey(p.provider, m.id) === fields.model))
  const unavailable = fields.model ? (JSON.parse(fields.model) as [string, string]) : null

  const toggle = (day: string) =>
    set({ days: fields.days.includes(day) ? fields.days.filter((d) => d !== day) : [...fields.days, day] })

  useBeforeLeave((go) => {
    if (!dirty || quiet.current) return go()
    const mine = sameLogin()
    void confirmLeave({
      title: t('routines.leave.title'),
      body: t('routines.leave.body'),
      confirmLabel: t('routines.leave.discard'),
      cancelLabel: t('routines.leave.keep'),
      tone: 'danger',
    }).then((discard) => discard && mine() && go())
  })
  useEffect(() => {
    if (!dirty) return
    const unload = (e: BeforeUnloadEvent) => e.preventDefault()
    window.addEventListener('beforeunload', unload)
    return () => window.removeEventListener('beforeunload', unload)
  }, [dirty])

  useEffect(() => {
    if (error) refusal.current?.scrollIntoView?.({ block: 'nearest' })
  }, [error])

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (busy || fields.days.length === 0) return
    setBusy(true)
    setError(null)
    const mine = sameLogin()
    try {
      const body = bodyFrom(fields)
      const saved = routineId
        ? await api<Routine>(`${ws(workspace)}/routines/${routineId}`, { method: 'PATCH', body })
        : await api<Routine>(`${ws(workspace)}/routines`, { method: 'POST', body })
      if (mine() && mounted.current) {
        if (routineId) setStored(JSON.stringify(body))
        else quiet.current = true
        onSaved(saved)
      }
    } catch (err) {
      if (mine() && mounted.current) setError(errorText(err))
    } finally {
      if (mounted.current) setBusy(false)
    }
  }

  return (
    <form className="ui-routine-form" onSubmit={submit} noValidate>
      {leaveDialog}
      <Field label={t('routines.form.name')} required>
        <Input value={fields.title} onChange={(e) => set({ title: e.target.value })} disabled={busy} />
      </Field>
      <Field
        label={t('routines.form.prompt')}
        hint={t('routines.form.promptCount', { count: [...fields.prompt].length, max: PROMPT_MAX })}
        required
      >
        <Textarea rows={6} value={fields.prompt} onChange={(e) => set({ prompt: e.target.value })} disabled={busy} />
      </Field>
      <fieldset className="ui-routine-days" disabled={busy}>
        <legend>{t('routines.form.days')}</legend>
        <div className="ui-routine-day-buttons">
          {WEEK.map((day) => (
            <Button
              key={day}
              size="sm"
              variant={fields.days.includes(day) ? 'primary' : 'secondary'}
              aria-pressed={fields.days.includes(day)}
              aria-label={t(`apps.schedule.days.${day}` as Key)}
              onClick={() => toggle(day)}
            >
              {f.weekdayShort(dayIndex(day))}
            </Button>
          ))}
        </div>
        {fields.days.length === 0 && <p className="ui-routine-help">{t('routines.form.noDays')}</p>}
      </fieldset>
      <SegmentedControl
        className="ui-routine-segments"
        label={t('routines.form.when')}
        value={fields.mode}
        onChange={(mode) => set({ mode })}
        disabled={busy}
        options={[
          { value: 'at', label: t('routines.form.atATime') },
          { value: 'every', label: t('routines.form.everyHours') },
        ]}
      />
      {fields.mode === 'at' ? (
        <Field label={t('routines.form.time')} required>
          <Input type="time" value={fields.at} onChange={(e) => set({ at: e.target.value })} disabled={busy} />
        </Field>
      ) : (
        <Field label={t('routines.form.hours')} hint={t('routines.form.hoursHelp')} required>
          <Input
            type="number"
            inputMode="numeric"
            min={1}
            max={HOURS_MAX}
            value={Number.isNaN(fields.hours) ? '' : fields.hours}
            onChange={(e) => set({ hours: e.target.value === '' ? Number.NaN : Number(e.target.value), minutes: 0 })}
            disabled={busy}
          />
        </Field>
      )}
      <Field label={t('routines.form.zone')} required>
        <Select value={fields.zone} onChange={(e) => set({ zone: e.target.value })} disabled={busy}>
          {zones.map((z) => (
            <option key={z} value={z}>
              {z}
            </option>
          ))}
        </Select>
      </Field>
      <p className="ui-routine-help">{t('routines.form.zoneHelp')} <Link href={routePath({ workspace, section: 'settings', item: 'profile' })}>{t('routines.form.profileLink')}</Link></p>
      <Field label={t('routines.form.model')} error={models.error ?? undefined} hint={t('routines.form.modelHelp')}>
        <Select value={fields.model} onChange={(e) => set({ model: e.target.value })} disabled={busy}>
          <option value="">{t('routines.form.modelDefault')}</option>
          {!known && unavailable && (
            <option value={fields.model}>
              {t('conversations.model.unavailable', { model: unavailable[1], provider: unavailable[0] })}
            </option>
          )}
          {providers.map((p) => (
            <optgroup key={p.provider} label={p.name}>
              {p.models.map((m) => (
                <option key={m.id} value={modelKey(p.provider, m.id)}>
                  {m.name}
                </option>
              ))}
            </optgroup>
          ))}
        </Select>
      </Field>
      <SegmentedControl
        className="ui-routine-segments"
        label={t('routines.form.notify')}
        value={fields.notify}
        onChange={(notify) => set({ notify })}
        disabled={busy}
        options={NOTIFY_MODES.map((m) => ({ value: m, label: t(`routines.notify.${m}` as Key) }))}
      />
      <p className="ui-routine-help">{t(`routines.notifyHelp.${fields.notify}` as Key)}</p>
      {error && (
        <div ref={refusal}>
          <Notice tone="danger">{error}</Notice>
        </div>
      )}
      <div className="ui-routine-form-actions">
        <Button type="submit" variant="primary" loading={busy} disabled={fields.days.length === 0}>
          {submitLabel}
        </Button>
        {onCancel && (
          <Button onClick={onCancel} disabled={busy}>
            {t('common.cancel')}
          </Button>
        )}
      </div>
    </form>
  )
}
