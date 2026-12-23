import { useState } from 'react'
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
import { sameLogin } from '../session'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import { type Place, placeNodeId } from './CliPlace'
import { Alert, CopyField, FormActions, type useAction } from './parts'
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

const PROGRAMS: Record<string, Record<string, string>> = {
  linux: {
    user: '~/.local/share/taskto/node/bin/taskto',
    protected: '/usr/local/libexec/taskto/taskto',
  },
  darwin: {
    user: '~/"Library/Application Support/taskto/node/bin/taskto"',
    protected: '"/Library/Application Support/taskto/node/libexec/taskto"',
  },
}

export function signInCommand(account: string, node: Pick<ComputerNode, 'os' | 'install'>): string | null {
  const program = PROGRAMS[node.os]?.[node.install]
  if (!program) return null
  const [cli, number] = account.split('-')
  return `${program} node login ${cli}${number ? ` --account ${number}` : ''}`
}

function OnTheComputer({ account, place }: { account: string; place: Place & { kind: 'computer' } }) {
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
  onSignedIn: () => void
}) {
  const t = useT()
  const [checking, setChecking] = useState(false)
  const [stillOut, setStillOut] = useState(false)
  const computer = place?.kind === 'computer' ? place : null
  const check = async (on: Place) => {
    const mine = sameLogin()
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
      if (saved.state === 'connected') onSignedIn()
      else setStillOut(true)
    })
    setChecking(false)
  }
  return (
    <div className="settings-panel-body">
      <Notice tone="danger">{t(whyKey(login))}</Notice>
      {computer && <OnTheComputer account={account} place={computer} />}
      {computer && stillOut && (
        <Notice tone="warning">
          {t('settings.cliAccounts.onComputer.stillOut', { name, computer: computer.name })}
        </Notice>
      )}
      <Alert error={action.error} />
      <FormActions>
        <Button loading={action.busy && !checking} disabled={checking} onClick={onRetry}>
          {t('app.tryAgain')}
        </Button>
        {computer && (
          <Button
            variant="ghost"
            loading={checking}
            disabled={action.busy && !checking}
            aria-label={t('common.labelFor', { label: t('settings.cliAccounts.place.refresh'), name })}
            onClick={() => check(computer)}
          >
            {t('settings.cliAccounts.place.refresh')}
          </Button>
        )}
      </FormActions>
      <OtherAccounts account={account} workspace={workspace} />
    </div>
  )
}
