import { useId } from 'react'
import type { Token } from '../api'
import { useT } from '../i18n'
import { Field } from '../ui/Field'
import { Heading } from '../ui/Heading'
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
  attach: false,
  waiting: false,
  load: false,
  write_docs: false,
  boards: false,
  apps: false,
}

const choices = ['write_docs', 'boards', 'apps'] as const

const switches = [
  'change',
  'questions',
  'shared',
  'files',
  'turn_files',
  'attach',
  'skills',
  'waiting',
  'routines',
] as const

function withSwitch(value: Grant, key: (typeof switches)[number], on: boolean): Grant {
  const next = { ...value, [key]: on }
  if (!next.files && next.turn_files) next.turn_files = false
  if (!next.turn_files && next.attach) next.attach = false
  return next
}

function Choices({
  value,
  onChange,
  disabled,
}: {
  value: Grant
  onChange: (grant: Grant) => void
  disabled?: boolean
}) {
  const t = useT()
  const id = useId()
  return (
    <section className="settings-form" aria-labelledby={`${id}-title`}>
      <Heading level={3} size="subsection" id={`${id}-title`}>
        {t('settings.tokens.choices')}
      </Heading>
      <p className="settings-muted">{t('settings.tokens.choicesHint')}</p>
      {choices.map((key) => (
        <div key={key} className="settings-choice">
          <Switch
            label={t(`settings.tokens.${key}`)}
            aria-describedby={`${id}-${key}`}
            checked={value[key] ?? false}
            disabled={disabled}
            onChange={(e) => onChange({ ...value, [key]: e.target.checked })}
          />
          <p id={`${id}-${key}`} className="settings-muted">
            {t(`settings.tokens.${key}Hint`)}
          </p>
        </div>
      ))}
    </section>
  )
}

export function AssistantGrant({
  value,
  admin,
  operator = false,
  onChange,
  disabled,
  fixedHost,
}: {
  value: Grant
  admin: boolean
  operator?: boolean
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
      <Choices value={value} onChange={onChange} disabled={disabled} />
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
          disabled={disabled || (key === 'turn_files' && !value.files) || (key === 'attach' && !value.turn_files)}
          onChange={(e) => onChange(withSwitch(value, key, e.target.checked))}
        />
      ))}
      {!fixedHost && (
        <Field label={t('settings.tokens.cli')} hint={t('settings.tokens.cliHint')}>
          <Select
            value={value.cli ?? 'off'}
            disabled={disabled}
            onChange={(e) => {
              const { cli_accounts, ...rest } = value
              onChange({
                ...rest,
                cli: e.target.value,
                ...(cli_accounts && e.target.value === 'ask' && { cli_accounts }),
              })
            }}
          >
            <option value="off">{t('settings.tokens.cliOff')}</option>
            <option value="ask">{t('settings.tokens.cliAsk')}</option>
          </Select>
        </Field>
      )}
      {!fixedHost && (
        <Switch
          label={t('settings.tokens.cli_accounts')}
          checked={value.cli_accounts ?? false}
          disabled={disabled || value.cli !== 'ask'}
          onChange={(e) => {
            const { cli_accounts: _, ...rest } = value
            onChange(e.target.checked ? { ...rest, cli_accounts: true } : rest)
          }}
        />
      )}
      {!fixedHost && (operator || value.load) && (
        <Switch
          label={t('settings.tokens.load')}
          checked={value.load ?? false}
          disabled={disabled}
          onChange={(e) => onChange({ ...value, load: e.target.checked })}
        />
      )}
      <p className="settings-muted">{t('settings.tokens.scopeHint')}</p>
    </>
  )
}
