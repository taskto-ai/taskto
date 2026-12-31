import type { RoutineCodingAgent } from '../api'
import type { ModelProvider } from '../conversations/ModelPicker'
import { modelName } from '../conversations/modelNames'
import { useT } from '../i18n'
import { Link, routePath } from '../router'
import { Field } from '../ui/Field'
import { Select } from '../ui/Select'
import { accountOptions, agentName, choiceOf, stateText } from './coding'
import { modelKey } from './fields'

type Props = {
  agent: RoutineCodingAgent
  names: ModelProvider[]
  value: string
  onChange: (key: string) => void
  disabled?: boolean
}

export function CodingFields({ agent, names, value, onChange, disabled }: Props) {
  const t = useT()
  const { provider, model, account } = choiceOf(value)
  const accounts = accountOptions(t, agent)
  const lost = account !== '' && !accounts.some((a) => a.value === account)
  const refused = !agent.models.includes(model)
  const named = names.find((p) => p.provider === provider)?.models ?? []
  const label = (id: string) => modelName(t, { provider }, { id, name: named.find((m) => m.id === id)?.name || id })
  return (
    <div className="ui-routine-coding">
      <Field
        label={t('routines.coding.account')}
        hint={t('routines.coding.accountHelp')}
        error={lost ? t('routines.coding.accountLost') : undefined}
        required
      >
        <Select
          value={account}
          disabled={disabled}
          onChange={(e) => onChange(modelKey(provider, model, e.target.value || undefined))}
        >
          {account === '' && <option value="">{t('routines.coding.chooseAccount')}</option>}
          {lost && <option value={account}>{t('routines.coding.lostAccount')}</option>}
          {accounts.map((a) => (
            <option key={a.value} value={a.value}>
              {a.label}
            </option>
          ))}
        </Select>
      </Field>
      <Field
        label={t('routines.coding.model')}
        error={refused ? t('routines.coding.modelRefused', { model: label(model) }) : undefined}
      >
        <Select
          value={model}
          disabled={disabled}
          onChange={(e) => onChange(modelKey(provider, e.target.value, account || undefined))}
        >
          {refused && <option value={model}>{label(model)}</option>}
          {agent.models.map((id) => (
            <option key={id} value={id}>
              {label(id)}
            </option>
          ))}
        </Select>
      </Field>
    </div>
  )
}

export function CodingStates({ workspace, agents }: { workspace: number; agents: RoutineCodingAgent[] }) {
  const t = useT()
  const states = [...new Set(agents.map((a) => a.state))].filter((state) => state !== 'ready')
  return states.map((state) => {
    const names = agents.filter((a) => a.state === state).map(agentName)
    const said = names.length > 1 ? t('routines.coding.both', { first: names[0], second: names[1] }) : names[0]
    return (
      <p key={state} className="ui-routine-help">
        {stateText(t, state, said)}{' '}
        {state === 'not_connected' && (
          <Link href={routePath({ workspace, section: 'settings', item: 'cli-accounts' })}>
            {t('routines.coding.connect')}
          </Link>
        )}
      </p>
    )
  })
}
