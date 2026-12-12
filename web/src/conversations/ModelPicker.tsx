import { type KeyboardEvent, type ReactNode, useId, useMemo, useState } from 'react'
import {
  api,
  CLI_PRODUCTS,
  type CliAccounts,
  cliAccountFor,
  cliOfProvider,
  codeText,
  errorText,
  type ModelRef,
} from '../api'
import { useFormat, useT } from '../i18n'
import { Link, routePath } from '../router'
import { Input } from '../ui/Input'
import { Menu, MenuButton, MenuGroup, MenuItem, MenuLink, MenuList } from '../ui/Menu'

export type { ModelRef }
export type ModelEntry = { id: string; name: string; context_window?: number; reasoning?: boolean }
export type ModelProvider = {
  provider: string
  name: string
  scope: string
  models: ModelEntry[]
  listed?: ModelEntry[]
}

export const hasModelChoices = (providers: ModelProvider[] | undefined) =>
  Boolean(providers?.some((p) => p.models.length > 0 || (p.listed?.length ?? 0) > 0))

export const MODEL_SEARCH_FROM = 8
export const LISTED_ROWS_SHOWN = 50

const modelKey = (m: ModelRef) => JSON.stringify([m.provider, m.model_id])

export function ModelPicker({
  workspace,
  url,
  providers,
  current,
  cli,
  claim,
  disabled,
  onOpen,
}: {
  workspace: number
  url: string
  providers: ModelProvider[]
  current?: ModelRef
  cli: CliAccounts | null | undefined
  claim: () => (m: ModelRef) => void
  disabled: boolean
  onOpen?: () => void
}) {
  const t = useT()
  const switchHelpId = useId()
  const [pending, setPending] = useState<ModelRef | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const selected = pending ?? current
  const owner = selected && providers.find((p) => p.provider === selected.provider)
  const entry =
    selected &&
    (owner?.models.find((m) => m.id === selected.model_id) ?? owner?.listed?.find((m) => m.id === selected.model_id))
  const account = (provider: string) => {
    const name = cliOfProvider(provider)
    return name && cli ? cliAccountFor(cli.accounts, name) : undefined
  }
  const nameOf = (p: ModelProvider, m: ModelEntry) =>
    p.scope === 'cli' ? t('conversations.model.cliOption', { provider: p.name, model: m.name }) : m.name
  const unavailable = selected
    ? t('conversations.model.unavailable', { model: selected.model_id, provider: selected.provider })
    : t('conversations.model.choose')

  const choose = async (model: ModelRef) => {
    if (busy || disabled) return
    const choose = claim()
    setPending(model)
    setBusy(true)
    setError(null)
    try {
      choose(await api<ModelRef>(url, { method: 'PUT', body: model }))
    } catch (e) {
      setError(errorText(e))
    } finally {
      setPending(null)
      setBusy(false)
    }
  }

  const selectedCli = cliOfProvider(selected?.provider)
  const selectedAccount = selected ? account(selected.provider) : undefined
  const settingsHref = routePath({ workspace, section: 'settings', item: 'cli-accounts' })
  const settings = (text: ReactNode) => (
    <Link key="settings" href={settingsHref}>
      {text}
    </Link>
  )

  return (
    <div className="ui-chat-model">
      <Menu align="start" onOpen={onOpen}>
        <MenuButton
          size="sm"
          className="ui-chat-toolbar-chip"
          label={t('conversations.model.label')}
          disabled={disabled}
          aria-busy={busy || undefined}
        >
          {owner && entry ? nameOf(owner, entry) : unavailable}
        </MenuButton>
        <MenuList describedBy={switchHelpId}>
          <ModelMenuItems
            providers={providers}
            selected={selected}
            known={!selected || Boolean(entry)}
            unavailable={unavailable}
            cli={cli}
            account={account}
            settingsHref={settingsHref}
            onChoose={choose}
          />
          <p id={switchHelpId} className="ui-chat-model-help">
            {t('conversations.model.switchHelp')}
          </p>
        </MenuList>
      </Menu>
      {error && (
        <span role="alert" className="ui-chat-model-note" data-tone="danger">
          {error}
        </span>
      )}
      {selectedCli && cli && !cli.enabled && cli.reason && (
        <span className="ui-chat-model-note">{codeText(cli.reason_code, undefined, cli.reason)}</span>
      )}
      {selectedCli && cli?.enabled && selectedAccount?.state !== 'connected' && (
        <span className="ui-chat-model-note">
          {t.rich(
            selectedAccount?.state === 'reconnect'
              ? 'conversations.model.signInAgain'
              : 'conversations.model.notConnected',
            { cli: CLI_PRODUCTS[selectedCli], link: settings },
          )}
        </span>
      )}
    </div>
  )
}

function ModelMenuItems({
  providers,
  selected,
  known,
  unavailable,
  cli,
  account,
  settingsHref,
  onChoose,
}: {
  providers: ModelProvider[]
  selected: ModelRef | undefined
  known: boolean
  unavailable: string
  cli: CliAccounts | null | undefined
  account: (provider: string) => ReturnType<typeof cliAccountFor>
  settingsHref: string
  onChoose: (m: ModelRef) => void
}) {
  const t = useT()
  const format = useFormat()
  const helpPrefix = useId()
  const [query, setQuery] = useState('')
  const index = useMemo(
    () =>
      providers.map((p) => {
        const offered = new Set(p.models.map((m) => m.id))
        return {
          p,
          models: p.models.map((m) => ({ m, text: `${p.name} ${m.name} ${m.id}`.toLocaleLowerCase() })),
          listed: (p.listed ?? [])
            .filter((m) => !offered.has(m.id))
            .map((m) => ({ m, text: `${p.name} ${m.name} ${m.id}`.toLocaleLowerCase() })),
        }
      }),
    [providers],
  )
  const total = index.reduce((n, g) => n + g.models.length + g.listed.length, 0)
  const searchable = total > MODEL_SEARCH_FROM
  const needle = searchable ? query.trim().toLocaleLowerCase() : ''
  const selectedKey = selected ? modelKey(selected) : ''
  const groups = index
    .map(({ p, models, listed }) => {
      const matches = (list: typeof models) => (needle ? list.filter((e) => e.text.includes(needle)) : list)
      const found = needle
        ? matches(listed).map((e) => e.m)
        : listed.filter((e) => modelKey({ provider: p.provider, model_id: e.m.id }) === selectedKey).map((e) => e.m)
      return {
        p,
        models: matches(models).map((e) => e.m),
        listed: found.slice(0, LISTED_ROWS_SHOWN),
        hidden: Math.max(0, found.length - LISTED_ROWS_SHOWN),
      }
    })
    .filter((g) => g.models.length + g.listed.length > 0)
  const matched = groups.reduce((n, g) => n + g.models.length + g.listed.length + g.hidden, 0)

  const searchKey = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key !== 'Enter' || e.nativeEvent.isComposing) return
    e.preventDefault()
    e.currentTarget
      .closest<HTMLElement>('[role="menu"]')
      ?.querySelector<HTMLElement>('[role="menuitemradio"]:not([aria-disabled])')
      ?.click()
  }

  return (
    <>
      {searchable && (
        <div className="ui-chat-model-search">
          <Input
            size="sm"
            type="text"
            data-menu-search=""
            aria-label={t('conversations.model.search')}
            placeholder={t('conversations.model.searchPlaceholder')}
            autoComplete="off"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={searchKey}
          />
        </div>
      )}
      {!known && !needle && (
        <MenuItem checked disabled onSelect={() => {}}>
          {unavailable}
        </MenuItem>
      )}
      {groups.map(({ p, models, listed, hidden }, index) => {
        const helpId = `${helpPrefix}-${index}`
        const state = cli && cliOfProvider(p.provider) ? (account(p.provider)?.state ?? 'disconnected') : 'connected'
        const signedIn = state === 'connected'
        const row = (m: ModelEntry, fromEndpoint: boolean) => {
          const meta = [
            fromEndpoint ? t('conversations.model.listedMark') : '',
            m.context_window ? t('conversations.model.context', { size: formatContext(format, m.context_window) }) : '',
            m.reasoning ? t('conversations.model.reasoning') : '',
            signedIn ? '' : t('conversations.model.notSignedIn'),
          ].filter(Boolean)
          return (
            <MenuItem
              key={m.id}
              describedBy={helpId}
              checked={modelKey({ provider: p.provider, model_id: m.id }) === selectedKey}
              onSelect={() => onChoose({ provider: p.provider, model_id: m.id })}
            >
              <span className={fromEndpoint ? 'ui-chat-model-item ui-chat-model-listed-item' : 'ui-chat-model-item'}>
                <span>{m.name}</span>
                {meta.length > 0 && <span className="ui-chat-model-meta">{meta.join(' · ')}</span>}
              </span>
            </MenuItem>
          )
        }
        return (
          <MenuGroup key={p.provider} label={p.name}>
            <p id={helpId} className="ui-chat-model-help">
              {t(cliOfProvider(p.provider) ? 'conversations.model.codingHelp' : 'conversations.model.serviceHelp')}
            </p>
            {models.map((m) => row(m, false))}
            {listed.map((m) => row(m, true))}
            {hidden > 0 && (
              <p className="ui-chat-model-listed-more">{t('conversations.model.listedMore', { count: hidden })}</p>
            )}
            {!signedIn && (
              <MenuLink href={settingsHref}>
                {t(state === 'reconnect' ? 'conversations.model.reconnectLink' : 'conversations.model.signInLink', {
                  cli: p.name,
                })}
              </MenuLink>
            )}
          </MenuGroup>
        )
      })}
      {searchable && (
        <p role="status" className={groups.length === 0 ? 'ui-chat-model-empty' : 'ui-visually-hidden'}>
          {groups.length === 0
            ? t('conversations.model.noMatch')
            : needle
              ? t('conversations.model.found', { count: matched })
              : ''}
        </p>
      )}
    </>
  )
}

function formatContext(format: ReturnType<typeof useFormat>, tokens: number): string {
  return format.number(tokens, { notation: 'compact', maximumFractionDigits: 1 })
}
