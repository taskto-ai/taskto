import { type FormEvent, useEffect, useId, useRef, useState } from 'react'
import { api, errorText, type Routine, ws } from '../api'
import type { ModelProvider } from '../conversations/ModelPicker'
import { modelName, unavailableModel } from '../conversations/modelNames'
import { onComputer } from '../conversations/modelReadiness'
import { type Key, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { useMounted } from '../mounted'
import { Link, routePath, useBeforeLeave } from '../router'
import { sameLogin } from '../session'
import { timeZones } from '../timezone'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Field } from '../ui/Field'
import { GroupLabel } from '../ui/GroupLabel'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { SegmentedControl } from '../ui/SegmentedControl'
import { Select } from '../ui/Select'
import { Textarea } from '../ui/Textarea'
import { CodingFields, CodingStates } from './CodingFields'
import { agentName, agentOf, choiceOf, codingCli, firstChoice, stateText, usable, useCodingAgents } from './coding'
import {
  bodyFrom,
  dayIndex,
  HOURS_MAX,
  modelKey,
  NOTIFY_MODES,
  PRECHECK_MAX,
  PROMPT_MAX,
  type RoutineFields,
  WEEK,
} from './fields'

export type ZoneSource = 'profile' | 'browser' | 'utc'

type Props = {
  workspace: number
  initial: RoutineFields
  routineId?: number
  zoneSource?: ZoneSource
  submitLabel: string
  onSaved: (routine: Routine) => void
  onCancel?: () => void
  onDirtyChange?: (dirty: boolean) => void
}

const codingValue = (cli: string) => `coding:${cli}`

export function RoutineForm({
  workspace,
  initial,
  routineId,
  zoneSource = 'profile',
  submitLabel,
  onSaved,
  onCancel,
  onDirtyChange,
}: Props) {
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
  const set = (change: Partial<RoutineFields>) => setFields((s) => ({ ...s, ...change }))

  const providers = (models.data ?? []).filter((p) => p.scope !== 'cli' && !p.provider.startsWith('cli-'))
  const agents = useCodingAgents(workspace)
  const chosen = choiceOf(fields.model)
  const cli = codingCli(chosen.provider)
  const agent = agentOf(agents.data, cli)
  const known =
    fields.model === '' || providers.some((p) => p.models.some((m) => modelKey(p.provider, m.id) === fields.model))
  const undecided = cli !== null && fields.model !== initial.model && !usable(fields.model, agent)
  const chooseModel = (value: string) => {
    const picked = agents.data?.find((a) => codingValue(a.cli) === value)
    set({ model: picked ? firstChoice(picked) : value })
  }
  const whenId = useId()
  const notifyId = useId()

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

  const cancel = () => {
    if (!onCancel) return
    if (!routineId || !dirty) return onCancel()
    const mine = sameLogin()
    void confirmLeave({
      title: t('routines.leave.title'),
      body: t('routines.leave.body'),
      confirmLabel: t('routines.leave.discard'),
      cancelLabel: t('routines.leave.keep'),
      tone: 'danger',
    }).then((discard) => discard && mine() && onCancel())
  }

  const once = fields.mode === 'once'
  const missingDay = once ? !fields.onceOn : fields.days.length === 0

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (busy || missingDay || undecided) return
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
        hint={`${t('routines.form.promptHelp')} ${t('routines.form.promptCount', { count: [...fields.prompt].length, max: PROMPT_MAX })}`}
        required
      >
        <Textarea rows={6} value={fields.prompt} onChange={(e) => set({ prompt: e.target.value })} disabled={busy} />
      </Field>
      <Field
        label={t('routines.form.precheck')}
        hint={t('routines.form.precheckHelp', { max: PRECHECK_MAX, count: [...fields.precheck].length })}
      >
        <Textarea
          rows={2}
          maxLength={PRECHECK_MAX}
          spellCheck={false}
          value={fields.precheck}
          onChange={(e) => set({ precheck: e.target.value })}
          disabled={busy}
        />
      </Field>
      <div className="ui-routine-choice">
        <GroupLabel as="div" id={whenId}>
          {t('routines.form.when')}
        </GroupLabel>
        <SegmentedControl
          className="ui-routine-segments"
          label={t('routines.form.when')}
          labelledBy={whenId}
          value={fields.mode}
          onChange={(mode) => set({ mode })}
          disabled={busy}
          options={[
            { value: 'once', label: t('routines.form.once') },
            { value: 'at', label: t('routines.form.atATime') },
            { value: 'every', label: t('routines.form.everyHours') },
          ]}
        />
      </div>
      {once ? (
        <Field label={t('routines.form.date')} required>
          <Input type="date" value={fields.onceOn} onChange={(e) => set({ onceOn: e.target.value })} disabled={busy} />
        </Field>
      ) : (
        <fieldset className="ui-routine-days" disabled={busy}>
          <legend>{t('routines.form.days')}</legend>
          <div className="ui-routine-day-buttons">
            {WEEK.map((day) => {
              const on = fields.days.includes(day)
              return (
                <Button
                  key={day}
                  size="sm"
                  className="ui-routine-day"
                  icon={on ? 'check' : undefined}
                  aria-pressed={on}
                  aria-label={t(`apps.schedule.days.${day}` as Key)}
                  onClick={() => toggle(day)}
                >
                  {f.weekdayShort(dayIndex(day))}
                </Button>
              )
            })}
          </div>
          {fields.days.length === 0 && <p className="ui-routine-help">{t('routines.form.noDays')}</p>}
        </fieldset>
      )}
      {fields.mode !== 'every' ? (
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
      {!once && (
        <Field label={t('routines.form.endDate')} hint={t('routines.form.endHelp')}>
          <Input
            type="date"
            value={fields.endDate}
            onChange={(e) => set({ endDate: e.target.value })}
            disabled={busy}
          />
        </Field>
      )}
      {once || fields.zone !== initial.zone ? (
        <Field label={t('routines.form.zone')} required>
          <Select value={fields.zone} disabled={busy} onChange={(e) => set({ zone: e.target.value })}>
            {timeZones(fields.zone).map((zone) => (
              <option key={zone} value={zone}>
                {zone}
              </option>
            ))}
          </Select>
        </Field>
      ) : (
        <p className="ui-routine-help">
          {t(routineId ? 'routines.form.savedZoneHelp' : (`routines.form.zoneHelp.${zoneSource}` as Key), {
            zone: fields.zone,
          })}{' '}
          <Link href={routePath({ workspace, section: 'settings', item: 'notifications' })}>
            {t('routines.form.zoneLink')}
          </Link>
        </p>
      )}
      <Field
        label={t('routines.form.model')}
        error={
          models.error ??
          agents.error ??
          (cli && agent && agent.state !== 'ready' ? stateText(t, agent.state, agentName(agent)) : undefined)
        }
        hint={cli ? t('routines.codingPaused') : undefined}
      >
        <Select
          value={cli ? codingValue(cli) : fields.model}
          onChange={(e) => chooseModel(e.target.value)}
          disabled={busy}
        >
          <option value="">{t('routines.form.modelDefault')}</option>
          {!known && !cli && (
            <option value={fields.model}>
              {unavailableModel(t, { provider: chosen.provider, model_id: chosen.model })}
            </option>
          )}
          <optgroup label={t('routines.coding.agents')}>
            {(agents.data ?? (cli ? [{ cli, state: 'ready' }] : [])).map((a) => (
              <option key={a.cli} value={codingValue(a.cli)} disabled={a.state !== 'ready'}>
                {a.state === 'ready' ? agentName(a) : t('routines.coding.unavailable', { agent: agentName(a) })}
              </option>
            ))}
          </optgroup>
          {providers.map((p) => (
            <optgroup
              key={p.provider}
              label={onComputer(p) ? t('conversations.model.yourComputer', { computer: p.name }) : p.name}
            >
              {p.models.map((m) => (
                <option key={m.id} value={modelKey(p.provider, m.id)}>
                  {modelName(t, p, m)}
                </option>
              ))}
            </optgroup>
          ))}
        </Select>
      </Field>
      {agents.data && <CodingStates workspace={workspace} agents={agents.data.filter((a) => a !== agent)} />}
      {agent?.state === 'ready' && (
        <CodingFields
          agent={agent}
          names={models.data ?? []}
          value={fields.model}
          onChange={(model) => set({ model })}
          disabled={busy}
        />
      )}
      <div className="ui-routine-choice">
        <GroupLabel as="div" id={notifyId}>
          {t('routines.form.notify')}
        </GroupLabel>
        <SegmentedControl
          className="ui-routine-segments"
          label={t('routines.form.notify')}
          labelledBy={notifyId}
          value={fields.notify}
          onChange={(notify) => set({ notify })}
          disabled={busy}
          options={NOTIFY_MODES.map((m) => ({ value: m, label: t(`routines.notify.${m}` as Key) }))}
        />
        <p className="ui-routine-help">{t(`routines.notifyHelp.${fields.notify}` as Key)}</p>
      </div>
      {error && (
        <div ref={refusal} className="ui-routine-refusal">
          <Notice tone="danger">{error}</Notice>
        </div>
      )}
      <div className="ui-routine-form-actions">
        <Button type="submit" variant="primary" loading={busy} disabled={missingDay || undecided}>
          {submitLabel}
        </Button>
        {onCancel && (
          <Button onClick={cancel} disabled={busy}>
            {t('common.cancel')}
          </Button>
        )}
      </div>
    </form>
  )
}
