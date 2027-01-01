import { type FormEvent, useEffect, useRef, useState } from 'react'
import {
  ApiError,
  api,
  CLI_ACCOUNTS,
  type CliAccount,
  type CliAccounts,
  type CliLogin,
  type ComputerNode,
  cliAccountTitle,
  codeText,
  errorText,
  forAccount,
  MAX_CLI_ACCOUNTS,
  type NodeList,
  type TermsCliName,
} from '../api'
import { currentWindows, usedPercent, usedText, useUsageRefresh, windowLabel } from '../CliWindows'
import { type Key, t as translate, useFormat, useT } from '../i18n'
import { AgentMark } from '../ui/providerMarks/ProviderMark'

export { windowLabel } from '../CliWindows'

import { useLoad } from '../load'
import { sameLogin } from '../session'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Field } from '../ui/Field'
import { Heading } from '../ui/Heading'
import type { IconName } from '../ui/Icon'
import { Input } from '../ui/Input'
import { Meter } from '../ui/Meter'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import type { Scope } from './areas'
import { accountPlace, eligibleComputers, type Place, PlaceStatus, placeNodeId, RunsOn, SERVER_PLACE } from './CliPlace'
import { CliSignInFailed, COMPUTER_OFFLINE, OtherAccounts } from './CliSignInFailed'
import { OpenCodeCard, OpenCodeKeyForm } from './OpenCodeAccount'
import { Alert, CopyField, FormActions, Loading, Section, SettingsTab, useAction } from './parts'
import { SharedCliAccountsPanel } from './SharedCliAccounts'
import { SwitchingPanel } from './SwitchingPanel'

export const LOGIN_POLL_MS = 2000
const LOGIN_POLL_MAX_MS = 30_000
const LOGIN_POLL_LIMIT_MS = 16 * 60_000

export const CLI_TERMS: Record<TermsCliName, string> = {
  claude: 'https://code.claude.com/docs/en/legal-and-compliance',
  codex: 'https://openai.com/policies/terms-of-use/',
  grok: 'https://x.ai/legal/terms-of-service',
  antigravity: 'https://policies.google.com/terms',
}

const STATE_LABEL: Record<CliAccount['state'], Key> = {
  connected: 'settings.cliAccounts.state.connected',
  reconnect: 'settings.cliAccounts.state.reconnect',
  disconnected: 'settings.cliAccounts.state.disconnected',
}

export function CliAccountsTab({
  workspace,
  scope = 'mine',
  user,
  computers = false,
  operator = false,
}: {
  workspace?: number
  scope?: Scope
  user?: number
  computers?: boolean
  operator?: boolean
} = {}) {
  if (scope === 'workspace' && workspace !== undefined)
    return <WorkspaceCliAccounts workspace={workspace} operator={operator} />
  return <MyCliAccounts workspace={workspace} user={user} computers={computers} operator={operator} />
}

function WorkspaceCliAccounts({ workspace, operator }: { workspace: number; operator: boolean }) {
  const t = useT()
  return (
    <SettingsTab title={t('settings.tabs.cliAccounts')}>
      <SharedCliAccountsPanel workspace={workspace} admin operator={operator} />
    </SettingsTab>
  )
}

function MyCliAccounts({
  workspace,
  user,
  computers,
  operator,
}: {
  workspace?: number
  user?: number
  computers: boolean
  operator: boolean
}) {
  const list = useLoad(() => api<CliAccounts>(CLI_ACCOUNTS), [])
  useUsageRefresh(list, !!list.data?.enabled && list.data.accounts.some((a) => a.state === 'connected' && !a.login))
  const nodes = useLoad(
    () =>
      computers && user !== undefined
        ? api<NodeList>('/api/me/nodes', { headers: forAccount(user) }).then((r) => eligibleComputers(r.nodes))
        : Promise.resolve(null),
    [computers, user],
  )
  const places = computers ? (nodes.data ?? []) : []
  const t = useT()
  const runtimeOff = !!list.data && !list.data.enabled && isRuntimeOff(list.data)
  return (
    <SettingsTab title={t('settings.tabs.cliAccounts')}>
      {list.data && !list.data.enabled && (
        <Notice tone="neutral">
          {runtimeOff ? (
            <AvailabilityHelp operator={operator} />
          ) : list.data.reason ? (
            codeText(list.data.reason_code, undefined, list.data.reason)
          ) : (
            t('settings.cliAccounts.off')
          )}
        </Notice>
      )}
      <Section title={t('settings.cliAccounts.title')} help={t('settings.cliAccounts.intro')}>
        {list.data?.enabled && list.data.accounts.length > 0 && (
          <p className="settings-muted">
            {t('settings.cliAccounts.supported', {
              names: [...new Set(list.data.accounts.map((a) => a.name))].join(', '),
            })}
          </p>
        )}
        <Alert error={list.error ?? nodes.error} />
        {computers && nodes.error && (
          <FormActions>
            <Button size="sm" onClick={nodes.reload}>
              {t('app.tryAgain')}
            </Button>
          </FormActions>
        )}
        {!list.data && !list.error && <Loading />}
        {list.data?.enabled &&
          list.data.accounts.map((a, i, all) => (
            <div key={a.id} className="settings-cli-account">
              {a.cli === 'opencode' ? (
                <OpenCodeCard account={a} operator={operator} onChanged={list.reload} />
              ) : (
                <AccountCard
                  account={list.error ? { ...a, limits: [] } : a}
                  paired={computers && a.cli !== 'antigravity'}
                  computers={places}
                  workspace={workspace}
                  operator={operator}
                  onChanged={list.reload}
                />
              )}
              {a.cli !== 'antigravity' && all[i + 1]?.cli !== a.cli && (
                <AddAccount
                  accounts={all.filter((b) => b.cli === a.cli)}
                  paired={computers}
                  computers={places}
                  workspace={workspace}
                  onChanged={list.reload}
                />
              )}
            </div>
          ))}
      </Section>
      {list.data?.enabled && <SwitchingPanel workspace={workspace} />}
      {workspace !== undefined && (
        <SharedCliAccountsPanel workspace={workspace} admin={false} operator={operator} runtimeOff={runtimeOff} />
      )}
    </SettingsTab>
  )
}

function isRuntimeOff(data: CliAccounts): boolean {
  return data.reason_code === 'cli_workers_off' || data.mode === 'off'
}

export function AvailabilityHelp({ operator, name }: { operator: boolean; name?: string }) {
  const t = useT()
  return (
    <>
      {name ? t('settings.cliAccounts.missingHelp', { name }) : t('settings.cliAccounts.offHelp')}{' '}
      {operator ? (
        <a
          href="https://github.com/taskto-ai/taskto/blob/main/docs/install.md#cli-workers"
          target="_blank"
          rel="noopener noreferrer"
        >
          {t('settings.cliAccounts.installGuide')}
        </a>
      ) : (
        t('settings.cliAccounts.askOperator')
      )}
    </>
  )
}

function AddAccount({
  accounts,
  paired,
  computers,
  workspace,
  onChanged,
}: {
  accounts: CliAccount[]
  paired: boolean
  computers: ComputerNode[]
  workspace?: number
  onChanged: () => void
}) {
  const t = useT()
  const [chosen, setChosen] = useState<Place>(SERVER_PLACE)
  const [signingIn, setSigningIn] = useState(false)
  const first = accounts[0]
  const placed = computers.length > 0
  const onServer = accounts.find((a) => a.node_id === null)
  const serverReady = onServer ? onServer.available : true
  if (!first || (!serverReady && !placed) || (first.cli === 'opencode' && !first.available)) return null
  if (accounts.length >= MAX_CLI_ACCOUNTS)
    return (
      <p className="settings-muted">
        {t('settings.cliAccounts.accountLimit', { max: MAX_CLI_ACCOUNTS, name: first.name })}
      </p>
    )
  if (accounts.some((a) => a.state === 'disconnected'))
    return <p className="settings-muted">{t('settings.cliAccounts.connectFirst', { name: first.name })}</p>
  const used = new Set(accounts.map((a) => a.slot))
  let next = 2
  while (used.has(next)) next++
  if (next > MAX_CLI_ACCOUNTS) return null
  return (
    <div className="settings-cli-add">
      {first.cli === 'opencode' ? (
        <OpenCodeKeyForm
          account={`${first.cli}-${next}`}
          name={cliAccountTitle({ ...first, slot: next, label: '' })}
          recover
          onDone={onChanged}
        />
      ) : (
        <>
          {placed && (
            <RunsOn
              quiet
              name={first.name}
              place={chosen}
              computers={computers}
              disabled={signingIn}
              onChange={setChosen}
            />
          )}
          {(chosen.kind !== 'server' || serverReady) && (
            <CliLoginFlow
              account={`${first.cli}-${next}`}
              name={first.name}
              label={t('settings.cliAccounts.addAnother')}
              icon="plus"
              place={paired ? (placed ? chosen : SERVER_PLACE) : undefined}
              workspace={workspace}
              onActive={setSigningIn}
              onConnected={onChanged}
            />
          )}
        </>
      )}
      <p className="settings-muted">
        {t(first.cli === 'opencode' ? 'settings.cliAccounts.opencode.ownKey' : 'settings.cliAccounts.ownLogin')}
      </p>
    </div>
  )
}

const STATE_TONE: Record<CliAccount['state'], 'success' | 'warning' | 'neutral'> = {
  connected: 'success',
  reconnect: 'warning',
  disconnected: 'neutral',
}

function AccountCard({
  account: a,
  paired,
  computers,
  workspace,
  operator,
  onChanged,
}: {
  account: CliAccount
  paired: boolean
  computers: ComputerNode[]
  workspace?: number
  operator: boolean
  onChanged: () => void
}) {
  const action = useAction()
  const [confirmDialog, confirm] = useConfirm()
  const t = useT()
  const [chosen, setChosen] = useState<Place | null>(null)
  const [signingIn, setSigningIn] = useState(false)
  const stillPaired = useRef(paired)
  stillPaired.current = paired
  const title = cliAccountTitle(a)
  const place = paired ? accountPlace(a) : SERVER_PLACE
  const unconnected = a.state === 'disconnected'
  const where = !paired
    ? SERVER_PLACE
    : unconnected
      ? (chosen ?? (place.kind === 'gone' ? SERVER_PLACE : place))
      : place
  const offline = where.kind === 'computer' && !where.online
  const keepKnown = (next: Place) =>
    setChosen(next.kind === 'computer' && place.kind === 'computer' && next.id === place.id ? place : next)
  const usable = unconnected
    ? where.kind === 'computer'
      ? !offline
      : a.available
    : place.kind !== 'gone' && !offline && a.available
  const canCheck = usable && !(unconnected && where.kind === 'computer')
  const check = () =>
    action.run(() => api(`${CLI_ACCOUNTS}/${a.id}/check`, { method: 'POST', body: {} })).then(onChanged)
  const disconnect = async () => {
    const mine = sameLogin()
    const yes = await confirm({
      title:
        place.kind === 'computer'
          ? t('settings.cliAccounts.place.disconnectQuestion', { name: title, computer: place.name })
          : t('settings.cliAccounts.disconnectQuestion', { name: title }),
      confirmLabel: t('settings.cliAccounts.disconnectConfirm'),
      tone: 'danger',
    })
    if (yes && mine()) {
      action.run(() => api(`${CLI_ACCOUNTS}/${a.id}`, { method: 'DELETE' })).then((ok) => ok && mine() && onChanged())
    }
  }
  const move = async (next: Place) => {
    const mine = sameLogin()
    const yes = await confirm({
      title: t('settings.cliAccounts.place.moveQuestion', {
        name: title,
        place: next.kind === 'computer' ? next.name : t('settings.cliAccounts.place.server'),
      }),
      body: t('settings.cliAccounts.place.moveBody'),
      confirmLabel: t('settings.cliAccounts.place.moveConfirm'),
    })
    if (!yes || !mine() || !stillPaired.current) return
    const moved = await action.run(() =>
      api(`${CLI_ACCOUNTS}/${a.id}`, { method: 'PATCH', body: { node_id: placeNodeId(next) } }),
    )
    if (moved && mine()) onChanged()
  }

  return (
    <Panel as="section" plain className="settings-panel-body" aria-label={title}>
      <header className="settings-section-head">
        <div className="settings-section-titles">
          <Heading level={3} className="settings-person-name">
            <AgentMark cli={a.cli} />
            {title}
            <Badge tone={STATE_TONE[a.state] ?? 'neutral'}>
              {STATE_LABEL[a.state] ? t(STATE_LABEL[a.state]) : a.state}
            </Badge>
          </Heading>
          {a.auth_method && (
            <p className="settings-section-help">
              {t(
                a.auth_method === 'claude.ai'
                  ? 'settings.cliAccounts.methodClaude'
                  : a.auth_method === 'chatgpt'
                    ? 'settings.cliAccounts.methodChatGPT'
                    : a.auth_method === 'api_key'
                      ? 'settings.cliAccounts.methodApiKey'
                      : 'settings.cliAccounts.methodUnknown',
              )}
            </p>
          )}
        </div>
        {(usable || place.kind !== 'server') && (
          <div className="settings-section-actions">
            {canCheck && (
              <Button
                size="sm"
                aria-label={t('settings.cliAccounts.checkNamed', { name: title })}
                loading={action.busy}
                onClick={check}
              >
                {t('settings.cliAccounts.check')}
              </Button>
            )}
            {a.state !== 'disconnected' && (
              <Button
                size="sm"
                variant="ghost"
                aria-label={t('common.labelFor', { label: t('settings.cliAccounts.disconnect'), name: title })}
                disabled={action.busy}
                onClick={disconnect}
              >
                {t('settings.cliAccounts.disconnect')}
              </Button>
            )}
          </div>
        )}
      </header>
      {paired && (!unconnected || offline) && <PlaceStatus place={where} name={title} onRefresh={onChanged} />}
      {!usable && place.kind === 'server' && (
        <Notice tone="neutral">
          <AvailabilityHelp operator={operator} name={a.name} />
        </Notice>
      )}
      {!usable && place.kind === 'computer' && place.online && (
        <Notice tone="neutral">{t('settings.cliAccounts.place.notInstalled', { name: place.name })}</Notice>
      )}
      <Alert error={action.error} />
      {paired && (computers.length > 0 || where.kind !== 'server') && (
        <RunsOn
          name={title}
          place={where}
          computers={computers}
          disabled={action.busy || signingIn}
          onChange={unconnected ? keepKnown : move}
        />
      )}
      {a.state !== 'disconnected' && <LabelForm account={a} onChanged={onChanged} />}
      {usable && (
        <>
          <CliLoginFlow
            account={a.id}
            name={title}
            offer={a.state !== 'connected'}
            label={a.state === 'reconnect' ? t('settings.cliAccounts.reconnect') : t('settings.cliAccounts.connect')}
            initial={a.login}
            place={paired ? where : undefined}
            workspace={workspace}
            onActive={setSigningIn}
            onConnected={onChanged}
          />
          <p className="settings-muted">
            {where.kind === 'computer'
              ? t('settings.cliAccounts.place.ownSubscription', { name: where.name })
              : t('settings.cliAccounts.ownSubscription')}{' '}
            {a.cli !== 'opencode' && (
              <a href={CLI_TERMS[a.cli]} target="_blank" rel="noopener noreferrer">
                {t('settings.actions.termsOf', { name: a.name })}
              </a>
            )}
          </p>
        </>
      )}
      <CliLimits account={a} />
      {confirmDialog}
    </Panel>
  )
}

function LabelForm({ account: a, onChanged }: { account: CliAccount; onChanged: () => void }) {
  const [label, setLabel] = useState(a.label)
  const action = useAction()
  const t = useT()
  const [saved, setSaved] = useState(a.label)
  if (saved !== a.label) {
    setSaved(a.label)
    setLabel(a.label)
  }
  const save = (e: FormEvent) => {
    e.preventDefault()
    action
      .run(() => api(`${CLI_ACCOUNTS}/${a.id}`, { method: 'PATCH', body: { label: label.trim() } }))
      .then((ok) => ok && onChanged())
  }
  return (
    <form
      className="settings-form"
      onSubmit={save}
      aria-label={t('settings.cliAccounts.nameOf', { name: cliAccountTitle(a) })}
    >
      <div className="settings-form-row">
        <Field label={t('settings.actions.name')}>
          <Input
            value={label}
            onChange={(e) => setLabel(e.target.value)}
            maxLength={40}
            placeholder={t('settings.cliAccounts.namePlaceholder')}
          />
        </Field>
        <Button type="submit" loading={action.busy} disabled={label.trim() === a.label}>
          {t('settings.actions.save')}
        </Button>
      </div>
      <Alert error={action.error} />
    </form>
  )
}

const live = (l: CliLogin | null | undefined) => l?.state === 'starting' || l?.state === 'waiting'

const shown = (l: CliLogin | null | undefined) =>
  l && (live(l) || l.state === 'failed' || l.state === 'expired') ? l : null

export function CliLoginFlow({
  account,
  name,
  label,
  offer = true,
  initial,
  icon,
  place,
  workspace,
  onActive,
  onConnected,
}: {
  account: string
  name: string
  label: string
  offer?: boolean
  initial?: CliLogin | null
  icon?: IconName
  place?: Place
  workspace?: number
  onActive?: (active: boolean) => void
  onConnected: () => void
}) {
  const [login, setLogin] = useState<CliLogin | null>(() => (offer || live(initial) ? shown(initial) : null))
  const [began, setBegan] = useState(() => (place?.kind === 'computer' ? place.name : ''))
  const [connected, setConnected] = useState(false)
  const action = useAction()
  const t = useT()
  const base = `${CLI_ACCOUNTS}/${account}/login`
  const done = useRef(onConnected)
  done.current = onConnected

  const body = useRef<HTMLDivElement>(null)
  const refocus = useRef(false)
  useEffect(() => {
    if (login || !refocus.current) return
    refocus.current = false
    body.current?.focus()
  }, [login])
  const signedIn = (focused = false) => {
    refocus.current = focused
    setConnected(true)
    setLogin(null)
    done.current()
  }
  const update = (next: CliLogin) => {
    setLogin(next)
    if (next.state === 'connected') {
      signedIn()
    } else if (next.state === 'cancelled') {
      setLogin(null)
    }
  }
  const start = () => {
    setConnected(false)
    setPollError(null)
    const body = place ? { node_id: placeNodeId(place) } : {}
    const mine = sameLogin()
    action.run(async () => {
      const next = await api<CliLogin>(base, { method: 'POST', body }).catch((e: unknown) => {
        if (mine()) throw e
        return null
      })
      if (!next || !mine()) return
      setBegan(place?.kind === 'computer' ? place.name : '')
      update(next)
    })
  }
  const cancel = () =>
    action
      .run(() => api(base, { method: 'DELETE' }))
      .then((ok) => {
        if (!ok) return
        setPollError(null)
        setLogin(null)
      })

  const polling = live(login)
  const activeRef = useRef(onActive)
  activeRef.current = onActive
  useEffect(() => {
    activeRef.current?.(polling || action.busy)
    return () => activeRef.current?.(false)
  }, [polling, action.busy])
  const remoteEnded = place === undefined && began !== ''
  useEffect(() => {
    if (!remoteEnded) return
    setLogin(null)
    setBegan('')
    setPollError(null)
  }, [remoteEnded])
  const [pollError, setPollError] = useState<string | null>(null)
  const [tick, setTick] = useState(0)
  const failures = useRef(0)
  const pollingSince = useRef(0)
  const updateRef = useRef(update)
  updateRef.current = update
  useEffect(() => {
    if (!polling) {
      pollingSince.current = 0
      return
    }
    void tick
    pollingSince.current ||= Date.now()
    if (Date.now() - pollingSince.current > LOGIN_POLL_LIMIT_MS) {
      setPollError(translate('settings.cliAccounts.tookTooLong'))
      return
    }
    let stopped = false
    const delay = Math.min(LOGIN_POLL_MS * 2 ** failures.current, LOGIN_POLL_MAX_MS)
    const timer = setTimeout(async () => {
      try {
        const next = await api<CliLogin>(base)
        if (stopped) return
        failures.current = 0
        setPollError(null)
        updateRef.current(next)
      } catch (e) {
        if (stopped) return
        if (e instanceof ApiError && e.status === 404) {
          setLogin(null)
          setPollError(e.code === 'not_found' ? errorText(e) : translate('settings.cliAccounts.endedOnServer'))
          return
        }
        failures.current++
        setPollError(errorText(e))
      }
      if (!stopped) setTick((n) => n + 1)
    }, delay)
    return () => {
      stopped = true
      clearTimeout(timer)
    }
  }, [polling, tick, base])

  if (!login) {
    return (
      <div className="settings-panel-body" ref={body} tabIndex={-1}>
        {connected && !offer && <Notice tone="success">{t('settings.cliAccounts.signedIn', { name })}</Notice>}
        <Alert error={action.error ?? pollError} />
        {offer && (
          <FormActions>
            <Button
              icon={icon}
              aria-label={t('common.labelFor', { label, name })}
              loading={action.busy}
              onClick={start}
            >
              {label}
            </Button>
          </FormActions>
        )}
        {offer && action.code === COMPUTER_OFFLINE && <OtherAccounts account={account} workspace={workspace} />}
      </div>
    )
  }
  if (!live(login)) {
    return (
      <CliSignInFailed
        key={place ? placeNodeId(place) : null}
        login={login}
        account={account}
        name={name}
        place={place}
        workspace={workspace}
        action={action}
        onRetry={start}
        onSignedIn={signedIn}
      />
    )
  }
  return (
    <Panel
      as="section"
      plain
      className="settings-panel-body settings-cli-login"
      aria-label={t('settings.cliAccounts.signingIn', { name })}
    >
      {login.state === 'starting' || !login.url ? (
        <p className="settings-muted">{t('settings.cliAccounts.starting', { name })}</p>
      ) : (
        <SignIn login={login} name={name} />
      )}
      {login.state === 'waiting' && login.needs_code && login.url && (
        <CodeForm base={base} name={name} onSent={update} />
      )}
      {login.state === 'waiting' && !login.needs_code && login.url && (
        <p className="settings-muted">{t('settings.cliAccounts.waiting')}</p>
      )}
      {began && <p className="settings-muted">{t('settings.cliAccounts.place.signingInOn', { name: began })}</p>}
      <Alert error={action.error ?? pollError} />
      <FormActions>
        <Button variant="ghost" disabled={action.busy} onClick={cancel}>
          {t('common.cancel')}
        </Button>
      </FormActions>
    </Panel>
  )
}

function SignIn({ login, name }: { login: CliLogin; name: string }) {
  const t = useT()
  const url = login.url ?? ''
  const trusted = login.url_trusted && url.startsWith('https://')
  const message: Key = login.needs_code
    ? login.code
      ? 'settings.cliAccounts.signInAtWithCode'
      : 'settings.cliAccounts.signInAt'
    : login.code
      ? 'settings.cliAccounts.openWithCode'
      : 'settings.cliAccounts.open'
  return (
    <>
      {trusted ? (
        <p className="settings-text">
          {t.rich(message, {
            url,
            link: (text) => (
              <a href={url} target="_blank" rel="noopener noreferrer">
                {text}
              </a>
            ),
          })}
        </p>
      ) : (
        <>
          <div role="alert">
            <Notice tone="warning" live={false}>
              {t('settings.cliAccounts.untrusted', { name })}
            </Notice>
          </div>
          <p className="settings-text">
            <code>{url}</code>
          </p>
          {login.code && <p className="settings-text">{t('settings.cliAccounts.enterCodeThere')}</p>}
        </>
      )}
      {login.code && (
        <CopyField
          value={login.code}
          label={t('settings.cliAccounts.oneTimeCode')}
          name={t('settings.cliAccounts.theCode')}
        />
      )}
    </>
  )
}

function CodeForm({ base, name, onSent }: { base: string; name: string; onSent: (l: CliLogin) => void }) {
  const [code, setCode] = useState('')
  const action = useAction()
  const t = useT()
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const value = code.trim()
    if (!value) return
    action.run(async () => {
      onSent(await api<CliLogin>(`${base}/code`, { method: 'POST', body: { code: value } }))
      setCode('')
    })
  }
  return (
    <form className="settings-form" onSubmit={submit} aria-label={t('settings.cliAccounts.codeOf', { name })}>
      <div className="settings-form-row">
        <Field label={t('settings.cliAccounts.pasteCode')} required>
          <Input
            value={code}
            onChange={(e) => setCode(e.target.value)}
            autoComplete="off"
            spellCheck={false}
            maxLength={512}
          />
        </Field>
        <Button type="submit" loading={action.busy} disabled={!code.trim()}>
          {t('settings.cliAccounts.sendCode')}
        </Button>
      </div>
      <Alert error={action.error} />
    </form>
  )
}

export function CliLimits({ account: a }: { account: CliAccount }) {
  const t = useT()
  const f = useFormat()
  const when = (time: string) => (Number.isNaN(new Date(time).getTime()) ? time : f.dateTime(time))
  if (a.cli === 'grok') return <p className="settings-muted">{t('settings.cliAccounts.limits.grokNone')}</p>
  const limits = currentWindows(a.limits, a.limits_at)
  if (!limits.length) return <p className="settings-muted">{t('settings.cliAccounts.limits.none')}</p>
  return (
    <div className="settings-limits">
      <Heading level={4} size="subsection">
        {t('settings.cliAccounts.limits.title')}
      </Heading>
      <ul className="settings-limits-list">
        {limits.map((l) => {
          const label = windowLabel(l)
          const used = usedPercent(l)
          return (
            <li key={l.window} aria-label={label} className="settings-limit">
              <span className="settings-person-name">
                {label}
                {l.status === 'allowed_warning' && (
                  <Badge tone="warning">{t('settings.cliAccounts.limits.close')}</Badge>
                )}
                {l.plan && <span>{t('settings.cliAccounts.limits.plan', { plan: l.plan })}</span>}
                {(l.status === 'rejected' || used === 100) && (
                  <Badge tone="danger">{t('settings.cliAccounts.limits.reached')}</Badge>
                )}
              </span>
              {used !== undefined && (
                <span className="settings-meter">
                  <Meter max={100} value={used} label={t('settings.cliAccounts.limits.usedNamed', { name: label })} />
                  <span>{usedText(t, f, used)}</span>
                </span>
              )}
              {l.resets_at && (
                <span className="settings-muted">
                  {t('settings.cliAccounts.limits.resets', { time: when(l.resets_at) })}
                </span>
              )}
              {!l.resets_at && <span className="settings-muted">{t('settings.cliAccounts.limits.unknownReset')}</span>}
              {l.observed_at && (
                <span className="settings-muted">
                  {t('settings.cliAccounts.limits.asOf', { time: when(l.observed_at) })}
                </span>
              )}
              {l.detail && <span className="settings-muted">{l.detail}</span>}
            </li>
          )
        })}
      </ul>
      {a.limits_at && limits.some((l) => !l.observed_at) && (
        <p className="settings-muted">{t('settings.cliAccounts.limits.asOf', { time: when(a.limits_at) })}</p>
      )}
    </div>
  )
}
