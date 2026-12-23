import { useRef, useState } from 'react'
import {
  api,
  CLI_ACCOUNTS,
  type CliAccount,
  type CliAccounts,
  type CliLogin,
  type CliLoginReason,
  type ComputerNode,
  cliAccountTitle,
  type NodeList,
  type SharedCliAccounts,
  ws,
} from '../api'
import { type Key, useT } from '../i18n'
import { useLoad } from '../load'
import { type Installed, nodeCommand } from '../nodeCommand'
import { sameLogin } from '../session'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import { type Place, placeNodeId, SERVER_PLACE } from './CliPlace'
import { Alert, CopyField, FormActions, type useAction } from './parts'
import { SignInTerminal } from './SignInTerminal'
import './CliSignInFailed.css'

const REASONS: Record<CliLoginReason, Key> = {
  not_started: 'settings.cliAccounts.reason.not_started',
  link_not_recognised: 'settings.cliAccounts.reason.link_not_recognised',
  cli_refused: 'settings.cliAccounts.reason.cli_refused',
  expired: 'settings.cliAccounts.expired',
  not_signed_in: 'settings.cliAccounts.reason.not_signed_in',
  status_unreadable: 'settings.cliAccounts.reason.status_unreadable',
}

export const COMPUTER_OFFLINE = 'cli_node_offline'

function whyKey(login: CliLogin): Key {
  if (login.reason && Object.hasOwn(REASONS, login.reason)) return REASONS[login.reason]
  return login.state === 'expired' ? 'settings.cliAccounts.expired' : 'settings.cliAccounts.failed'
}

function signInArgs(account: string) {
  const [cli, number] = account.split('-')
  return `${cli}${number ? ` --account ${number}` : ''}`
}

export function signInCommand(account: string, node: Installed): string | null {
  return node.os === 'windows' ? null : nodeCommand(node, `login ${signInArgs(account)}`)
}

function OnTheComputer({
  account,
  place,
  ...terminal
}: {
  account: string
  place: Place & { kind: 'computer' }
  workspace?: number
  onOpening: () => void
  onOver: () => void
}) {
  const t = useT()
  const nodes = useLoad(() => api<NodeList>('/api/me/nodes'), [])
  const node: ComputerNode | undefined = nodes.data?.nodes.find((n) => n.id === place.id)
  const command = node && signInCommand(account, node)
  if (!command) return null
  return (
    <>
      <p className="settings-text">{t('settings.cliAccounts.onComputer.help', { name: place.name })}</p>
      <CopyField
        value={command}
        label={t('settings.cliAccounts.onComputer.command')}
        name={t('settings.cliAccounts.onComputer.theCommand')}
      />
      {node.behind && (
        <p className="settings-muted">{t('settings.cliAccounts.onComputer.update', { name: place.name })}</p>
      )}
      <SignInTerminal account={account} node={node} {...terminal} />
    </>
  )
}

function OnTheServer({ account }: { account: string }) {
  const t = useT()
  return (
    <>
      <p className="settings-text">{t('settings.cliAccounts.onServer.help')}</p>
      <CopyField
        value={`taskto cli-login ${signInArgs(account)}`}
        label={t('settings.cliAccounts.onComputer.command')}
        name={t('settings.cliAccounts.onComputer.theCommand')}
      />
      <p className="settings-muted">{t('settings.cliAccounts.onServer.data')}</p>
    </>
  )
}

const ready = (a: CliAccount) => a.state === 'connected' && a.available && (a.node_id === null || a.node_online)

export function OtherAccounts({ account, workspace }: { account: string; workspace?: number }) {
  const t = useT()
  const own = useLoad(() => api<CliAccounts>(CLI_ACCOUNTS), [])
  const shared = useLoad(
    () => (workspace === undefined ? Promise.resolve(null) : api<SharedCliAccounts>(`${ws(workspace)}/cli-accounts`)),
    [workspace],
  )
  const ownAllowed = workspace === undefined || (!!shared.data && shared.data.mode !== 'shared')
  const mine = ownAllowed ? (own.data?.accounts ?? []).filter((a) => a.id !== account && ready(a)) : []
  const offered = shared.data?.enabled && shared.data.mode !== 'own' ? shared.data.accounts : []
  if (!mine.length && !offered.length) return null
  return (
    <>
      <p className="settings-text">{t('settings.cliAccounts.others.title')}</p>
      <ul className="settings-cli-others">
        {mine.map((a) => (
          <li key={a.id}>{cliAccountTitle(a)}</li>
        ))}
        {offered.map((a) => (
          <li key={`shared-${a.id}`}>
            {t('settings.cliAccounts.others.shared', {
              name: a.label ? t('settings.cliAccounts.accountLabeled', { name: a.name, label: a.label }) : a.name,
            })}
          </li>
        ))}
      </ul>
      <p className="settings-muted">{t('settings.cliAccounts.others.choose')}</p>
    </>
  )
}

export function CliSignInFailed({
  login,
  account,
  name,
  place,
  workspace,
  action,
  onRetry,
  onSignedIn,
}: {
  login: CliLogin
  account: string
  name: string
  place?: Place
  workspace?: number
  action: ReturnType<typeof useAction>
  onRetry: () => void
  onSignedIn: (focused: boolean) => void
}) {
  const t = useT()
  const root = useRef<HTMLDivElement>(null)
  const opened = useRef(0)
  const [checking, setChecking] = useState(false)
  const [stillOut, setStillOut] = useState(false)
  const computer = place?.kind === 'computer' ? place : null
  const own = useLoad(() => api<CliAccounts>(CLI_ACCOUNTS), [])
  const onServer = (!place || place.kind === 'server') && own.data?.mode === 'local'
  const target = computer ?? (onServer ? SERVER_PLACE : null)
  const check = async (on: Place) => {
    const mine = sameLogin()
    const at = opened.current
    setStillOut(false)
    setChecking(true)
    await action.run(async () => {
      const body = { node_id: placeNodeId(on) }
      const saved = await api<CliAccount>(`${CLI_ACCOUNTS}/${account}/check`, { method: 'POST', body }).catch(
        (e: unknown) => {
          if (mine()) throw e
          return null
        },
      )
      if (!saved || !mine()) return
      if (saved.state === 'connected') onSignedIn(root.current?.contains(document.activeElement) === true)
      else if (at === opened.current) setStillOut(true)
    })
    setChecking(false)
  }
  return (
    <div className="settings-panel-body" ref={root}>
      <Notice tone="danger">{t(whyKey(login))}</Notice>
      {computer && (
        <OnTheComputer
          account={account}
          place={computer}
          workspace={workspace}
          onOpening={() => {
            opened.current++
            setStillOut(false)
          }}
          onOver={() => check(computer)}
        />
      )}
      {onServer && <OnTheServer account={account} />}
      {target && stillOut && (
        <Notice tone="warning">
          {computer
            ? t('settings.cliAccounts.onComputer.stillOut', { name, computer: computer.name })
            : t('settings.cliAccounts.onServer.stillOut', { name })}
        </Notice>
      )}
      <Alert error={action.error} />
      <FormActions>
        <Button loading={action.busy && !checking} disabled={checking} onClick={onRetry}>
          {t('app.tryAgain')}
        </Button>
        {target && (
          <Button
            variant="ghost"
            loading={checking}
            disabled={action.busy && !checking}
            aria-label={t('common.labelFor', { label: t('settings.cliAccounts.place.refresh'), name })}
            onClick={() => check(target)}
          >
            {t('settings.cliAccounts.place.refresh')}
          </Button>
        )}
      </FormActions>
      <OtherAccounts account={account} workspace={workspace} />
    </div>
  )
}
