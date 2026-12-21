import { type FormEvent, useState } from 'react'
import {
  type AdoptionSettings,
  type AdoptionSettingsChanged,
  ApiError,
  adoptionSettingsPath,
  api,
  errorText,
} from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { toast } from '../ui/Toast'
import { Alert, FormActions, Loading, Section, useAction } from './parts'

const MIN_GROUP = { min: 3, max: 1000 }
const MINUTES_PER_REPLY = { min: 1, max: 240 }

type Parsed = { ok: true; value: number | null } | { ok: false }

function whole(text: string, range: { min: number; max: number }, optional: boolean): Parsed {
  const trimmed = text.trim()
  if (trimmed === '') return optional ? { ok: true, value: null } : { ok: false }
  if (!/^\d+$/.test(trimmed)) return { ok: false }
  const value = Number(trimmed)
  if (value < range.min || value > range.max) return { ok: false }
  return { ok: true, value }
}

type Replacement = { workspace: number; settings: AdoptionSettings; notice: string | null }

export function AdoptionSettingsPanel({ workspace, onSaved }: { workspace: number; onSaved: () => void }) {
  const t = useT()
  const loaded = useLoad(() => api<AdoptionSettings>(adoptionSettingsPath(workspace)), [workspace])
  const [replaced, setReplaced] = useState<Replacement | null>(null)
  const newer = replaced?.workspace === workspace ? replaced : null
  const settings = newer?.settings ?? loaded.data
  return (
    <Section title={t('settings.adoption.settings.title')} help={t('settings.adoption.settings.help')}>
      <Alert error={loaded.error} />
      {newer?.notice && <Notice tone="warning">{newer.notice}</Notice>}
      {settings === undefined && !loaded.error && <Loading lines={3} />}
      {settings && (
        <SettingsForm
          key={`${workspace}-${settings.version}`}
          workspace={workspace}
          settings={settings}
          onReplaced={(next, notice) => setReplaced({ workspace, settings: next, notice })}
          onSaved={onSaved}
        />
      )}
    </Section>
  )
}

function SettingsForm({
  workspace,
  settings,
  onReplaced,
  onSaved,
}: {
  workspace: number
  settings: AdoptionSettings
  onReplaced: (settings: AdoptionSettings, notice: string | null) => void
  onSaved: () => void
}) {
  const t = useT()
  const f = useFormat()
  const { busy, error, code, run } = useAction()
  const [group, setGroup] = useState(String(settings.min_group_size))
  const [minutes, setMinutes] = useState(settings.minutes_per_turn === null ? '' : String(settings.minutes_per_turn))
  const groupValue = whole(group, MIN_GROUP, false)
  const minutesValue = whole(minutes, MINUTES_PER_REPLY, true)
  const valid = groupValue.ok && minutesValue.ok
  const changed =
    valid && (groupValue.value !== settings.min_group_size || minutesValue.value !== settings.minutes_per_turn)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (busy || !groupValue.ok || !minutesValue.ok || !changed) return
    const body = {
      min_group_size: groupValue.value,
      minutes_per_turn: minutesValue.value,
      version: settings.version,
    }
    const result: { saved: AdoptionSettings | null } = { saved: null }
    const ok = await run(async () => {
      try {
        result.saved = await api<AdoptionSettings>(adoptionSettingsPath(workspace), { method: 'PUT', body })
      } catch (err) {
        if (err instanceof ApiError && err.code === 'adoption_settings_changed') {
          onReplaced((err.body as AdoptionSettingsChanged).current, errorText(err))
          return
        }
        throw err
      }
    })
    if (ok && result.saved) {
      onReplaced(result.saved, null)
      toast({ message: t('settings.adoption.settings.saved'), tone: 'success' })
      onSaved()
    }
  }

  return (
    <form className="settings-form adoption-settings" onSubmit={submit} noValidate>
      <Field
        label={t('settings.adoption.settings.minGroup.label')}
        hint={t('settings.adoption.settings.minGroup.hint', {
          min: f.number(MIN_GROUP.min),
          max: f.number(MIN_GROUP.max),
        })}
        error={
          groupValue.ok
            ? undefined
            : t('settings.adoption.settings.minGroup.error', {
                min: f.number(MIN_GROUP.min),
                max: f.number(MIN_GROUP.max),
              })
        }
      >
        <Input
          type="number"
          inputMode="numeric"
          min={MIN_GROUP.min}
          max={MIN_GROUP.max}
          step={1}
          value={group}
          disabled={busy}
          onChange={(e) => setGroup(e.target.value)}
        />
      </Field>
      <Field
        label={t('settings.adoption.settings.minutes.label')}
        hint={t('settings.adoption.settings.minutes.hint', {
          min: f.number(MINUTES_PER_REPLY.min),
          max: f.number(MINUTES_PER_REPLY.max),
        })}
        error={
          minutesValue.ok
            ? undefined
            : t('settings.adoption.settings.minutes.error', {
                min: f.number(MINUTES_PER_REPLY.min),
                max: f.number(MINUTES_PER_REPLY.max),
              })
        }
      >
        <Input
          type="number"
          inputMode="numeric"
          min={MINUTES_PER_REPLY.min}
          max={MINUTES_PER_REPLY.max}
          step={1}
          value={minutes}
          disabled={busy}
          onChange={(e) => setMinutes(e.target.value)}
        />
      </Field>
      <Alert error={error} code={code} />
      <FormActions>
        <Button type="submit" variant="primary" loading={busy} disabled={!changed}>
          {t('settings.adoption.settings.save')}
        </Button>
        {valid && !changed && <span className="settings-muted">{t('settings.general.noChanges')}</span>}
      </FormActions>
    </form>
  )
}
