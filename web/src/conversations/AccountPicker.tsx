import { type ReactNode, useEffect, useState } from 'react'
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
  type NodeList,
  type SharedCliAccounts,
  ws,
} from '../api'
import { useComputers } from '../browser/computers'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { sameLogin } from '../session'
import { windowLabel } from '../settings/CliAccountsTab'
import { inDesktopApp } from '../settings/desktopApp'
import { Details } from '../ui/Details'
import { Menu, MenuButton, MenuItem, MenuList } from '../ui/Menu'
import { Meter } from '../ui/Meter'
import { AgentMark } from '../ui/providerMarks/ProviderMark'
import { Tooltip } from '../ui/Tooltip'
import { useComputerChoice } from './ComputerChoices'
import type { ModelProvider } from './ModelPicker'
import { ToolbarMark } from './ToolbarMark'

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
    <MenuItem
      key={a.selection}
      mark={<AgentMark cli={a.cli} />}
      checked={selected === a.selection}
      onSelect={() => onPick(a)}
    >
      <span className="ui-chat-model-item">
        {cliAccountTitle(a)}
        <Limits account={a} />
      </span>
    </MenuItem>
  ))
}

function Limits({ account: a }: { account: CliAccount }) {
  const t = useT()
  if (!a.limits.length) return <span className="ui-chat-model-meta">{t('settings.cliAccounts.limits.none')}</span>
  return a.limits.map((l) => <WindowReport key={l.window} window={l} fallback={a.limits_at} />)
}

type PickerProps = {
  accounts: CliAccount[]
  reload: () => void
  current?: ModelRef
  disabled?: boolean
  continuation?: boolean
  onChange: (m: ModelRef) => void
  computers?: { items: ReactNode; reopen: number; title: string | null }
}
export function AccountPicker({ accounts, reload, current, disabled, continuation, onChange, computers }: PickerProps) {
  const t = useT()
  const selected = accounts.find((a) => a.selection === current?.account)
  const last = accounts.find((a) => a.selection === current?.last_account)
  const choices = continuation
    ? accounts.filter((a) => a.selection !== (current?.last_account ?? current?.account))
    : accounts
  if (!choices.length && !computers?.items && (continuation || !current?.account)) return null
  const label = t('conversations.account.label')
  const automatic = t('conversations.account.auto')
  const shown = selected
    ? cliAccountTitle(selected)
    : current?.account
      ? (computers?.title ?? t('conversations.account.unavailable'))
      : last
        ? t('conversations.account.last', { name: cliAccountTitle(last) })
        : automatic
  const named = continuation ? t('conversations.account.continue') : shown
  const brief = selected?.label || shown
  return (
    <Menu align="start" onOpen={reload} reopen={computers?.reopen}>
      <Tooltip content={named} describes={false}>
        <MenuButton
          size="sm"
          className="ui-chat-toolbar-chip ui-chat-account"
          label={label}
          mark={<ToolbarMark name="person" />}
          full={named}
          disabled={disabled}
        >
          {continuation ? named : brief}
        </MenuButton>
      </Tooltip>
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
        {computers?.items}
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
  const paired = useComputers()
  const inApp = inDesktopApp()
  const nodes = useLoad(
    () => (paired && !inApp ? api<NodeList>('/api/me/nodes') : Promise.resolve(null)),
    [paired, inApp],
  )
  const [title, setTitle] = useState<string | null>(null)
  const all = list.data?.accounts ?? []
  const computers = useComputerChoice({
    workspace,
    enabled: inApp || (allowed && (nodes.data?.nodes.length ?? 0) > 0),
    current,
    onPick: (model, name) => {
      setTitle(name)
      list.reload()
      onChange(model)
    },
    detail: (selection) => {
      const account = all.find((a) => a.selection === selection)
      return account && <Limits account={account} />
    },
  })
  const usable = allowed && !list.error ? availableAccounts(list.data, providers) : []
  return (
    <>
      <AccountPicker
        accounts={computers.on ? usable.filter((a) => !a.node_id) : usable}
        current={current}
        reload={list.reload}
        onChange={(m) => {
          setTitle(null)
          onChange(m)
        }}
        disabled={disabled}
        computers={{ items: computers.items, reopen: computers.reopen, title }}
      />
      {computers.dialog}
    </>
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
