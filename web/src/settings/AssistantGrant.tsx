import type { Token } from '../api'
import { useT } from '../i18n'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Select } from '../ui/Select'
import { Switch } from '../ui/Switch'

export type Grant = NonNullable<Token['assistant']>

export const restricted: Grant = {
  host: '',
  open: 'blocked',
  shared: false,
  files: false,
  routines: false,
  change: false,
  skills: false,
  questions: false,
  turn_files: false,
}

const switches = ['change', 'questions', 'shared', 'files', 'turn_files', 'skills', 'routines'] as const

function withSwitch(value: Grant, key: (typeof switches)[number], on: boolean): Grant {
  const next = { ...value, [key]: on }
  return next.files || !next.turn_files ? next : { ...next, turn_files: false }
}

export function AssistantGrant({
  value,
  admin,
  onChange,
  disabled,
  fixedHost,
}: {
  value: Grant
  admin: boolean
  onChange: (grant: Grant) => void
  disabled?: boolean
  fixedHost?: boolean
}) {
  const t = useT()
  return (
    <>
      {!fixedHost && (
        <Field label={t('settings.tokens.host')} hint={t('settings.tokens.hostHint')}>
          <Input
            value={value.host}
            disabled={disabled}
            onChange={(e) => onChange({ ...value, host: e.target.value })}
            maxLength={253}
            autoComplete="off"
          />
        </Field>
      )}
      <Field label={t('settings.tokens.open')} hint={t('settings.tokens.modeHint')}>
        <Select value={value.open} disabled={disabled} onChange={(e) => onChange({ ...value, open: e.target.value })}>
          <option value="blocked">{t('settings.tokens.blocked')}</option>
          <option value="ask">{t('settings.tokens.ask')}</option>
          {admin && <option value="automatic">{t('settings.tokens.automatic')}</option>}
        </Select>
      </Field>
      {switches.map((key) => (
        <Switch
          key={key}
          label={t(`settings.tokens.${key}`)}
          checked={value[key] ?? false}
          disabled={disabled || (key === 'turn_files' && !value.files)}
          onChange={(e) => onChange(withSwitch(value, key, e.target.checked))}
        />
      ))}
      <p className="settings-muted">{t('settings.tokens.scopeHint')}</p>
    </>
  )
}
