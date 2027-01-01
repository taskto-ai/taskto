import { Fragment, type KeyboardEvent, type ReactNode, useId, useMemo, useState } from 'react'
import { api, CLI_PRODUCTS, CLI_SWITCHING, type CliSwitching, cliOfProvider, errorText, type ModelRef } from '../api'
import { CliWindows, useUsageRefresh } from '../CliWindows'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Link, routePath } from '../router'
import { Details } from '../ui/Details'
import { Input } from '../ui/Input'
import { Menu, MenuButton, MenuItem, MenuLink, MenuList, MenuSection } from '../ui/Menu'
import { Tooltip } from '../ui/Tooltip'
import { useComputerChoice } from './ComputerChoices'
import { cliModelName, isCliDefault, modelName, unavailableModel } from './modelNames'
import {
  type ModelReason,
  type ModelState,
  onComputer,
  reasonOf,
  stateOf,
  toolsOffKey,
  toolsOffOf,
} from './modelReadiness'
import { UseForNewChats } from './NewChatDefaults'
import { ModelMark } from './ToolbarMark'
import { useKeptTextQuestion } from './useKeptTextQuestion'

export { hasModelChoices } from './modelReadiness'
export type { ModelRef }
export type ModelEntry = {
  id: string
  name: string
  context_window?: number
  reasoning?: boolean
  tools_off?: string
  state?: ModelState
  reason?: ModelReason
}
export type ModelProvider = {
  provider: string
  name: string
  scope: string
  program?: string
  models: ModelEntry[]
  listed?: ModelEntry[]
  state?: ModelState
  reason?: ModelReason
}

export const MODEL_SEARCH_FROM = 8
export const LISTED_ROWS_SHOWN = 50

type Kind = 'service' | 'coding' | 'computer'

const SHARED_HELP = {
  service: 'conversations.model.serviceHelp',
  coding: 'conversations.model.codingHelp',
  computer: undefined,
} as const

const kindOf = (p: ModelProvider): Kind =>
  onComputer(p) ? 'computer' : cliOfProvider(p.provider) ? 'coding' : 'service'

const modelKey = (m: ModelRef) => JSON.stringify([m.provider, m.model_id])

export function ModelPicker({
  workspace,
  url,
  providers,
  current,
  claim,
  disabled,
  keepAccount = true,
  onPick,
  unset,
  ownLogins = false,
  onAccounts,
  onOpen,
}: {
  workspace: number
  url?: string
  providers: ModelProvider[]
  current?: ModelRef
  claim?: () => (m: ModelRef) => void
  disabled: boolean
  keepAccount?: boolean
  onPick?: (m: ModelRef) => void
  unset?: string
  ownLogins?: boolean
  onAccounts?: () => void
  onOpen?: () => void
}) {
  const t = useT()
  const switchHelpId = useId()
  const [pending, setPending] = useState<ModelRef | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const keptText = useKeptTextQuestion()
  const selected = pending ?? current
  const owner = selected && providers.find((p) => p.provider === selected.provider)
  const entry =
    selected &&
    (owner?.models.find((m) => m.id === selected.model_id) ?? owner?.listed?.find((m) => m.id === selected.model_id))
  const nameOf = (p: ModelProvider, m: ModelEntry) =>
    p.scope === 'cli'
      ? cliModelName(t, p, m)
      : onComputer(p)
        ? t('conversations.model.computerOption', { computer: p.name, model: m.name })
        : m.name
  const unavailable = selected ? unavailableModel(t, selected) : (unset ?? t('conversations.model.choose'))

  const named = owner && entry ? nameOf(owner, entry) : unavailable

  const choose = async (model: ModelRef) => {
    if (busy || disabled) return
    const body =
      !model.account && keepAccount && current?.account && current.provider === model.provider
        ? { ...model, account: current.account }
        : model
    if (onPick) return onPick(body)
    if (!url || !claim) return
    setPending(model)
    setBusy(true)
    setError(null)
    try {
      await keptText.asking(async (accepted) => {
        const choose = claim()
        choose(await api<ModelRef>(url, { method: 'PUT', body: { ...body, ...accepted } }))
      })
    } catch (e) {
      setError(errorText(e))
    } finally {
      setPending(null)
      setBusy(false)
    }
  }

  const computers = useComputerChoice({
    workspace,
    enabled: ownLogins && !disabled,
    current: selected,
    onPick: (model) => {
      onAccounts?.()
      void choose(model)
    },
  })
  const selectedCli = cliOfProvider(selected?.provider)
  const selectedReason = owner && entry ? reasonOf(owner, entry) : undefined
  const toolsOff = entry && !selectedReason ? toolsOffOf(entry) : undefined
  const settingsHref = routePath({ workspace, section: 'settings', item: 'cli-accounts' })
  const settings = (text: ReactNode) => (
    <Link key="settings" href={settingsHref}>
      {text}
    </Link>
  )

  return (
    <div className="ui-chat-model">
      <Menu align="start" onOpen={onOpen} reopen={computers.reopen}>
        <Tooltip content={named} describes={false}>
          <MenuButton
            size="sm"
            className="ui-chat-toolbar-chip"
            label={t('conversations.model.label')}
            mark={<ModelMark provider={owner} model={selected} />}
            full={named}
            disabled={disabled}
            aria-busy={busy || undefined}
          >
            {owner && entry ? (isCliDefault(owner.provider, entry.id) ? owner.name : entry.name) : unavailable}
          </MenuButton>
        </Tooltip>
        <MenuList describedBy={onPick ? undefined : switchHelpId}>
          <ModelMenuItems
            providers={providers}
            selected={selected}
            known={!selected || Boolean(entry)}
            unavailable={unavailable}
            settingsHref={settingsHref}
            onChoose={choose}
            computers={computers.items}
          />
          {!onPick && (
            <p id={switchHelpId} className="ui-chat-model-help">
              {t('conversations.model.switchHelp')}
            </p>
          )}
          {selected && owner && entry && !onComputer(owner) && (
            <UseForNewChats
              workspace={workspace}
              name={nameOf(owner, entry)}
              change={{ model: { provider: selected.provider, model_id: selected.model_id } }}
              used={({ model }) => model?.provider === selected.provider && model.model_id === selected.model_id}
            />
          )}
        </MenuList>
      </Menu>
      {computers.dialog}
      {keptText.dialog}
      {error && (
        <span role="alert" className="ui-chat-model-note" data-tone="danger">
          {error}
        </span>
      )}
      {selectedReason && owner && (
        <span className="ui-chat-model-note">
          {t.rich(`conversations.model.note.${selectedReason}`, {
            cli: selectedCli ? CLI_PRODUCTS[selectedCli] : owner.name,
            link: settings,
          })}
        </span>
      )}
      {toolsOff && owner && (
        <span className="ui-chat-model-note">
          {t(`${toolsOffKey(owner, toolsOff)}.note`, { computer: owner.name })}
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
  settingsHref,
  onChoose,
  computers,
}: {
  providers: ModelProvider[]
  selected: ModelRef | undefined
  known: boolean
  unavailable: string
  settingsHref: string
  onChoose: (m: ModelRef) => void
  computers: ReactNode
}) {
  const t = useT()
  const format = useFormat()
  const hasCli = providers.some((p) => p.scope === 'cli' && cliOfProvider(p.provider))
  const usage = useLoad(() => (hasCli ? api<CliSwitching>(CLI_SWITCHING) : Promise.resolve(null)), [hasCli])
  useUsageRefresh(usage, hasCli)
  const helpPrefix = useId()
  const [query, setQuery] = useState('')
  const index = useMemo(
    () =>
      providers.map((p) => {
        const offered = new Set(p.models.map((m) => m.id))
        return {
          p,
          models: p.models.map((m) => ({ m, text: `${p.name} ${modelName(t, p, m)} ${m.id}`.toLocaleLowerCase() })),
          listed: (p.listed ?? [])
            .filter((m) => !offered.has(m.id))
            .map((m) => ({ m, text: `${p.name} ${m.name} ${m.id}`.toLocaleLowerCase() })),
        }
      }),
    [providers, t],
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
  const ordered = [...new Set(groups.map((g) => kindOf(g.p)))].flatMap((kind) =>
    groups.filter((g) => kindOf(g.p) === kind),
  )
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
      {!needle && computers}
      {!known && !needle && (
        <MenuItem checked disabled onSelect={() => {}}>
          {unavailable}
        </MenuItem>
      )}
      {ordered.map(({ p, models, listed, hidden }, index) => {
        const kind = kindOf(p)
        const sharedHelp = SHARED_HELP[kind]
        const startsKind = index === 0 || kindOf(ordered[index - 1].p) !== kind
        const helpId = `${helpPrefix}-${sharedHelp ? kind : index}`
        const reasons = [...models, ...listed].map((m) => reasonOf(p, m))
        const anyReady = [...models, ...listed].some((m) => stateOf(p, m) === 'ready')
        const signIn = anyReady
          ? null
          : reasons.includes('cli_reconnect')
            ? 'reconnectLink'
            : reasons.includes('cli_not_connected')
              ? 'signInLink'
              : null
        const row = (m: ModelEntry, fromEndpoint: boolean) => {
          const reason = reasonOf(p, m)
          const toolsOff = toolsOffOf(m)
          const meta = [
            fromEndpoint ? t('conversations.model.listedMark') : '',
            m.context_window ? t('conversations.model.context', { size: formatContext(format, m.context_window) }) : '',
            m.reasoning ? t('conversations.model.reasoning') : '',
            toolsOff ? t(`${toolsOffKey(p, toolsOff)}.short`) : '',
            reason ? t(`conversations.model.short.${reason}`) : '',
          ].filter(Boolean)
          return (
            <MenuItem
              key={m.id}
              describedBy={helpId}
              checked={modelKey({ provider: p.provider, model_id: m.id }) === selectedKey}
              onSelect={() => onChoose({ provider: p.provider, model_id: m.id })}
            >
              <span className="ui-chat-model-item">
                <span>{modelName(t, p, m)}</span>
                {meta.length > 0 && <Details className="ui-chat-model-meta" items={meta} />}
              </span>
            </MenuItem>
          )
        }
        return (
          <Fragment key={p.provider}>
            {sharedHelp && startsKind && (
              <p id={helpId} className="ui-chat-model-help ui-menu-section-intro">
                {t(sharedHelp)}
              </p>
            )}
            <MenuSection
              provider={cliOfProvider(p.provider) ?? undefined}
              mark={<ModelMark provider={p} model={p} size={20} />}
              label={onComputer(p) ? t('conversations.model.yourComputer', { computer: p.name }) : p.name}
            >
              {kind === 'computer' && (
                <p id={helpId} className="ui-chat-model-help">
                  {t('conversations.model.computerHelp', { computer: p.name })}
                  {p.program === 'lmstudio' && ` ${t('conversations.model.linkHelp')}`}
                  {p.program === 'other' && ` ${t('conversations.model.cloudHelp')}`}
                </p>
              )}
              {!usage.error &&
                usage.data?.available
                  .filter(
                    (a) => a.kind === 'own' && a.cli === cliOfProvider(p.provider) && a.connected && a.limits?.length,
                  )
                  .map((a) => (
                    <span className="ui-chat-model-help ui-chat-model-item" key={a.id}>
                      <CliWindows account={a} named />
                    </span>
                  ))}
              {models.map((m) => row(m, false))}
              {listed.map((m) => row(m, true))}
              {hidden > 0 && (
                <p className="ui-chat-model-listed-more">{t('conversations.model.listedMore', { count: hidden })}</p>
              )}
              {signIn && <MenuLink href={settingsHref}>{t(`conversations.model.${signIn}`, { cli: p.name })}</MenuLink>}
            </MenuSection>
          </Fragment>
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
