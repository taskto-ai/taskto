import { type ReactNode, useEffect, useRef, useState } from 'react'
import {
  type AgentComputer,
  api,
  CLI_ACCOUNTS,
  type CliAccount,
  type ComputerAgent,
  type ComputerAgents,
  errorText,
  type Me,
  type NodeList,
  ws,
} from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { useMounted } from '../mounted'
import { routePath } from '../router'
import { sameLogin } from '../session'
import { CLI_TERMS, CliLoginFlow } from '../settings/CliAccountsTab'
import { NoPasswordDialog, PairDialog, ReviewDialog, WorkspacesDialog } from '../settings/ComputersTab'
import { settleHere } from '../settings/hereComputer'
import { Button, ButtonLink } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Notice } from '../ui/Notice'

export type PickedAccount = Pick<CliAccount, 'cli' | 'name' | 'label' | 'slot'> & { selection: string; model: string }

export const computerAgentsPath = (workspace: number) => `${ws(workspace)}/computer-agents`

type Held = Exclude<AgentComputer['state'], 'ready'>

export type Step =
  | { kind: 'pair' }
  | { kind: 'computer'; computer: AgentComputer & { state: Held }; here: boolean }
  | { kind: 'agent'; computer: AgentComputer; agent: ComputerAgent }

type StepProps = {
  workspace: number
  onClose: () => void
  onReturn: () => void
}

const NODES_POLL_MS = 3000

export function ComputerStep({
  step,
  onPick,
  ...props
}: StepProps & { step: Step; onPick: (a: PickedAccount) => void }) {
  const t = useT()
  if (step.kind === 'pair') return <PairStep {...props} />
  if (step.kind === 'agent') {
    const { computer, agent } = step
    if (agent.state !== 'not_installed')
      return <SignInStep {...props} computer={computer} agent={agent} onPick={onPick} />
    return (
      <CheckAgainDialog
        {...props}
        title={t('conversations.computers.installTitle', { cli: agent.name, name: computer.name })}
        ready={(list) =>
          list.computers
            .find((c) => c.id === computer.id)
            ?.agents.some((a) => a.cli === agent.cli && a.state !== 'not_installed') !== false
        }
      >
        <p className="settings-text">
          {t('conversations.computers.installHelp', { cli: agent.name, name: computer.name })}
        </p>
      </CheckAgainDialog>
    )
  }
  const { computer, here } = step
  if (computer.state === 'waiting' || computer.state === 'not_here')
    return <PlaceStep {...props} computer={computer.id} />
  return (
    <CheckAgainDialog
      {...props}
      title={t(`conversations.computers.step.${computer.state}`, { name: computer.name })}
      ready={(list) => list.computers.find((c) => c.id === computer.id)?.state !== computer.state}
    >
      <p className="settings-text">
        {computer.state === 'offline' && here
          ? t('conversations.computers.help.offlineHere')
          : t.rich(`conversations.computers.help.${computer.state}`, {
              command: (
                <code key="command">
                  {computer.state === 'paused' ? 'taskto node resume' : 'taskto node sudo-rules'}
                </code>
              ),
            })}
      </p>
    </CheckAgainDialog>
  )
}

function CheckAgainDialog({
  workspace,
  title,
  ready,
  onClose,
  onReturn,
  children,
}: StepProps & { title: string; ready: (list: ComputerAgents) => boolean; children: ReactNode }) {
  const t = useT()
  const mounted = useMounted()
  const [busy, setBusy] = useState(false)
  const [still, setStill] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const check = async () => {
    const same = sameLogin()
    setBusy(true)
    setStill(false)
    setError(null)
    try {
      const list = await api<ComputerAgents>(`${computerAgentsPath(workspace)}?fresh=1`)
      if (!same() || !mounted.current) return
      if (ready(list)) onReturn()
      else setStill(true)
    } catch (e) {
      if (same() && mounted.current) setError(errorText(e))
    } finally {
      if (mounted.current) setBusy(false)
    }
  }
  return (
    <Dialog
      open
      onClose={onClose}
      title={title}
      actions={
        <>
          <ButtonLink variant="ghost" href={routePath({ workspace, section: 'settings', item: 'computers' })}>
            {t('conversations.computers.settings')}
          </ButtonLink>
          <Button variant="primary" loading={busy} onClick={check}>
            {t('conversations.computers.checkAgain')}
          </Button>
        </>
      }
    >
      <div className="settings-form">
        {children}
        <p className="settings-muted" role="status">
          {still && t('conversations.computers.still')}
        </p>
        {error && <Notice tone="danger">{error}</Notice>}
      </div>
    </Dialog>
  )
}

const useMine = () => {
  const me = useLoad(() => api<Me>('/api/me'), [])
  const nodes = useLoad(() => api<NodeList>('/api/me/nodes'), [])
  return { me, nodes }
}

function Waiting({ title, error, onClose }: { title: string; error: string | null; onClose: () => void }) {
  const t = useT()
  return (
    <Dialog open onClose={onClose} title={title}>
      {error ? <Notice tone="danger">{error}</Notice> : <p role="status">{t('conversations.computers.loading')}</p>}
    </Dialog>
  )
}

function PairStep({ workspace, onClose, onReturn }: StepProps) {
  const t = useT()
  const { me, nodes } = useMine()
  const [before, setBefore] = useState<number[] | null>(null)
  const list = nodes.data?.nodes
  const reload = nodes.reload
  const added = before && list?.find((n) => !n.confirmed && !before.includes(n.id))
  useEffect(() => {
    if (before && list) settleHere(list)
  }, [before, list])
  useEffect(() => {
    if (!before || added) return
    const timer = window.setInterval(reload, NODES_POLL_MS)
    return () => window.clearInterval(timer)
  }, [before, added, reload])

  if (!me.data || !nodes.data)
    return (
      <Waiting title={t('conversations.computers.connect')} error={me.error ?? nodes.error ?? null} onClose={onClose} />
    )
  if (!me.data.has_password) return <NoPasswordDialog onClose={onClose} />
  if (added)
    return (
      <ReviewDialog
        node={added}
        all={me.data.workspaces}
        off={nodes.data.workspaces_off}
        asked={workspace}
        refresh={reload}
        onClose={onClose}
        onDone={onReturn}
      />
    )
  const known = nodes.data.nodes
  return <PairDialog here known={known} onClose={onClose} onMade={() => setBefore(known.map((n) => n.id))} />
}

function PlaceStep({ workspace, computer, onClose, onReturn }: StepProps & { computer: number }) {
  const t = useT()
  const { me, nodes } = useMine()
  const node = nodes.data?.nodes.find((n) => n.id === computer)
  const gone = nodes.data !== undefined && !node
  useEffect(() => {
    if (gone) onReturn()
  }, [gone, onReturn])
  if (!me.data || !nodes.data || !node)
    return (
      <Waiting title={t('conversations.computers.menu')} error={me.error ?? nodes.error ?? null} onClose={onClose} />
    )
  if (!me.data.has_password) return <NoPasswordDialog onClose={onClose} />
  const Ask = node.confirmed ? WorkspacesDialog : ReviewDialog
  return (
    <Ask
      node={node}
      all={me.data.workspaces}
      off={nodes.data.workspaces_off}
      asked={workspace}
      refresh={nodes.reload}
      onClose={onClose}
      onDone={onReturn}
    />
  )
}

function SignInStep({
  workspace,
  computer,
  agent,
  onClose,
  onPick,
}: StepProps & { computer: AgentComputer; agent: ComputerAgent; onPick: (a: PickedAccount) => void }) {
  const t = useT()
  const mounted = useMounted()
  const [phase, setPhase] = useState<'checking' | 'failed' | 'signed_out'>('checking')
  const [error, setError] = useState<string | null>(null)
  const [recovering, setRecovering] = useState(agent.state === 'reconnect')
  const check = async () => {
    const same = sameLogin()
    setPhase('checking')
    setError(null)
    try {
      const saved = await api<CliAccount>(`${CLI_ACCOUNTS}/${agent.account}/check`, {
        method: 'POST',
        body: { node_id: computer.id },
      })
      if (!same() || !mounted.current) return
      if (saved.state === 'connected' && saved.selection && saved.node_id === computer.id) {
        onPick({ ...saved, selection: saved.selection, model: agent.model })
        return
      }
      setRecovering(saved.state === 'reconnect')
      setPhase('signed_out')
    } catch (e) {
      if (!same() || !mounted.current) return
      setError(errorText(e))
      setPhase('failed')
    }
  }
  const latest = useRef(check)
  latest.current = check
  const began = useRef(false)
  useEffect(() => {
    if (began.current) return
    began.current = true
    void latest.current()
  }, [])
  const cli = agent.name
  return (
    <Dialog
      open
      onClose={onClose}
      title={t('conversations.computers.signInTitle', { cli, name: computer.name })}
      actions={
        phase === 'failed' ? (
          <Button variant="primary" onClick={check}>
            {t('conversations.computers.checkAgain')}
          </Button>
        ) : undefined
      }
    >
      <div className="settings-form">
        {phase === 'checking' && <p role="status">{t('conversations.computers.checking', { name: computer.name })}</p>}
        {error && <Notice tone="danger">{error}</Notice>}
        {phase === 'signed_out' && (
          <>
            <p className="settings-text">{t('conversations.computers.signInHelp', { name: computer.name })}</p>
            <CliLoginFlow
              account={agent.account}
              name={cli}
              label={recovering ? t('settings.cliAccounts.reconnect') : t('conversations.computers.signIn', { cli })}
              place={{ kind: 'computer', id: computer.id, name: computer.name, online: true }}
              workspace={workspace}
              onConnected={check}
            />
            {agent.cli !== 'opencode' && (
              <p className="settings-muted">
                <a href={CLI_TERMS[agent.cli]} target="_blank" rel="noopener noreferrer">
                  {t('settings.actions.termsOf', { name: cli })}
                </a>
              </p>
            )}
          </>
        )}
      </div>
    </Dialog>
  )
}
