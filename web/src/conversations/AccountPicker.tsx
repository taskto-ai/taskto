import { useEffect, useState } from 'react'
import {
  api,
  CLI_ACCOUNTS,
  type CliAccount,
  type CliAccounts,
  type CliLimit,
  cliAccountTitle,
  cliOfProvider,
  errorText,
  type ModelRef,
  type SharedCliAccounts,
  ws,
} from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { sameLogin } from '../session'
import { windowLabel } from '../settings/CliAccountsTab'
import { Details } from '../ui/Details'
import { Menu, MenuButton, MenuItem, MenuList } from '../ui/Menu'
import { Meter } from '../ui/Meter'
import type { ModelProvider } from './ModelPicker'

export function usePersonalAccounts(workspace: number, enabled: boolean) {
  const access = useLoad(
    () =>
      enabled
        ? api<SharedCliAccounts>(`${ws(workspace)}/cli-accounts`).then(
            (r) => r.mode === 'own' || r.mode === 'own_else_shared',
          )
        : Promise.resolve(false),
    [workspace, enabled],
  )
  return enabled && !access.error && access.data === true
}

export function availableAccounts(accounts: CliAccounts | null | undefined, providers: ModelProvider[]) {
  return (accounts?.accounts ?? []).filter(
    (a) =>
      a.selection &&
      a.available &&
      a.state === 'connected' &&
      (!a.node_id || a.node_online) &&
      providers.some(
        (p) => p.scope === 'cli' && cliOfProvider(p.provider) === a.cli && p.models.some((m) => m.id === 'default'),
      ),
  )
}

type Report = CliLimit & { observed_at?: string; plan?: string }

function WindowReport({ window: l, fallback }: { window: Report; fallback: string | null }) {
  const t = useT()
  const f = useFormat()
  const at = l.observed_at ?? fallback
  const age = Date.now() - Date.parse(at ?? '')
  if (l.resets_at ? !(Date.parse(l.resets_at) > Date.now()) : !(age >= -300_000 && age < 3600000))
    return <span className="ui-chat-model-meta">{t('conversations.account.stale', { name: windowLabel(l) })}</span>
  const used = l.used_percent === undefined ? undefined : Math.min(100, Math.max(0, l.used_percent))
  const label = windowLabel(l)
  return (
    <span className="ui-chat-model-meta">
      <Details
        items={[
          label,
          l.plan,
          used !== undefined &&
            t('settings.cliAccounts.limits.used', {
              percent: f.number((used < 100 ? Math.min(used, 99.99) : used) / 100, {
                style: 'percent',
                maximumFractionDigits: 2,
              }),
            }),
          (used === 100 || l.status === 'rejected') && t('settings.cliAccounts.limits.reached'),
          l.resets_at
            ? t('settings.cliAccounts.limits.resets', { time: f.dateTime(l.resets_at) })
            : t('conversations.account.noReset'),
          at && Number.isFinite(age)
            ? t('conversations.account.reported', { time: f.dateTime(at) })
            : t('conversations.account.noTime'),
        ]}
      />
      {used !== undefined && (
        <Meter value={used} max={100} label={t('settings.cliAccounts.limits.usedNamed', { name: label })} />
      )}
    </span>
  )
}

function Choices({
  accounts,
  reload,
  selected,
  onPick,
}: {
  accounts: CliAccount[]
  reload: () => void
  selected?: string
  onPick: (a: CliAccount) => void
}) {
  const t = useT()
  useEffect(() => {
    const refresh = () => {
      if (!document.hidden) reload()
    }
    const timer = window.setInterval(refresh, 30_000)
    document.addEventListener('visibilitychange', refresh)
    return () => {
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', refresh)
    }
  }, [reload])
  return accounts.map((a) => (
    <MenuItem key={a.selection} checked={selected === a.selection} onSelect={() => onPick(a)}>
      <span className="ui-chat-model-item">
        {cliAccountTitle(a)}
        {!a.limits.length && <span className="ui-chat-model-meta">{t('settings.cliAccounts.limits.none')}</span>}
        {a.limits.map((l) => (
          <WindowReport key={l.window} window={l} fallback={a.limits_at} />
        ))}
      </span>
    </MenuItem>
  ))
}

type PickerProps = {
  accounts: CliAccount[]
  reload: () => void
  current?: ModelRef
  disabled?: boolean
  continuation?: boolean
  onChange: (m: ModelRef) => void
}
export function AccountPicker({ accounts, reload, current, disabled, continuation, onChange }: PickerProps) {
  const t = useT()
  const selected = accounts.find((a) => a.selection === current?.account)
  const last = accounts.find((a) => a.selection === current?.last_account)
  const choices = continuation
    ? accounts.filter((a) => a.selection !== (current?.last_account ?? current?.account))
    : accounts
  if (!choices.length && (continuation || !current?.account)) return null
  const label = t('conversations.account.label')
  const automatic = t('conversations.account.auto')
  const shown = selected
    ? cliAccountTitle(selected)
    : current?.account
      ? t('conversations.account.unavailable')
      : last
        ? t('conversations.account.last', { name: cliAccountTitle(last) })
        : automatic
  return (
    <Menu align="start" onOpen={reload}>
      <MenuButton className="ui-chat-toolbar-chip" label={label} disabled={disabled}>
        {continuation ? t('conversations.account.continue') : shown}
      </MenuButton>
      <MenuList>
        {!continuation && (
          <MenuItem
            checked={!current?.account}
            onSelect={() => onChange({ provider: current?.provider ?? '', model_id: current?.model_id ?? '' })}
          >
            {automatic}
          </MenuItem>
        )}
        <Choices
          accounts={choices}
          reload={reload}
          selected={current?.account}
          onPick={(a) =>
            onChange({
              provider: `cli-${a.cli}`,
              model_id: current && cliOfProvider(current.provider) === a.cli ? current.model_id : 'default',
              account: a.selection,
            })
          }
        />
      </MenuList>
    </Menu>
  )
}

export function FirstAccount({
  workspace,
  providers,
  current,
  onChange,
  disabled,
}: {
  workspace: number
  providers: ModelProvider[]
  current?: ModelRef
  onChange: (m: ModelRef) => void
  disabled: boolean
}) {
  const allowed = usePersonalAccounts(workspace, true)
  const list = useLoad(() => (allowed ? api<CliAccounts>(CLI_ACCOUNTS) : Promise.resolve(null)), [workspace, allowed])
  return (
    <AccountPicker
      accounts={allowed && !list.error ? availableAccounts(list.data, providers) : []}
      current={current}
      reload={list.reload}
      onChange={onChange}
      disabled={disabled}
    />
  )
}

export function ConversationAccount({
  base,
  claim,
  ...props
}: Omit<PickerProps, 'onChange'> & { base: string; claim: () => (m: ModelRef) => void }) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const save = async (model: ModelRef) => {
    const same = sameLogin()
    const choose = claim()
    setBusy(true)
    setError('')
    try {
      const saved = await api<ModelRef>(`${base}/model`, { method: 'PUT', body: model })
      if (same()) choose(saved)
    } catch (e) {
      if (same()) setError(errorText(e))
    } finally {
      if (same()) setBusy(false)
    }
  }
  return (
    <>
      <AccountPicker {...props} disabled={props.disabled || busy} onChange={save} />
      {error && (
        <span role="alert" className="ui-chat-model-note" data-tone="danger">
          {error}
        </span>
      )}
    </>
  )
}
