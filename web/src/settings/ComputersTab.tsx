import { type FormEvent, type ReactNode, useEffect, useId, useRef, useState } from 'react'
import {
  ApiError,
  api,
  type ComputerDoctor,
  type ComputerNode,
  forAccount,
  type NodeList,
  type NodePairing,
  type Workspace,
} from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { onSessionChange, sameLogin } from '../session'
import { Badge } from '../ui/Badge'
import { Button, ButtonLink } from '../ui/Button'
import { Checkbox } from '../ui/Checkbox'
import { useConfirm } from '../ui/ConfirmDialog'
import { Details } from '../ui/Details'
import { Dialog } from '../ui/Dialog'
import { Disclosure } from '../ui/Disclosure'
import { EmptyState } from '../ui/EmptyState'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { ComputerActivity } from './ComputerActivity'
import { ComputerChecks } from './ComputerChecks'
import { ComputerFolders } from './ComputerFolders'
import { ComputerJobs } from './ComputerJobs'
import { ComputerModels } from './ComputerModels'
import { ComputerTerminal } from './ComputerTerminal'
import { inDesktopApp, pairLink } from './desktopApp'
import { expectHere, settleHere, useComputersHere } from './hereComputer'
import { Alert, CopyButton, FormError, Loading, SettingsTab, useAction } from './parts'
import { useReauth } from './useReauth'
import './Computers.css'

export { useReauth }

type Open =
  | { kind: 'pair'; here: boolean }
  | { kind: 'review' | 'rename' | 'workspaces' | 'folders' | 'terminal' | 'models' | 'checks'; node: ComputerNode }

function newer(a: ComputerDoctor | undefined, b: ComputerDoctor | null): ComputerDoctor | null {
  if (!a) return b
  return !b || Date.parse(a.read_at) >= Date.parse(b.read_at) ? a : b
}

function useConnection() {
  const t = useT()
  const f = useFormat()
  return (node: ComputerNode) => {
    if (!node.last_seen_at) return t('settings.computers.neverConnected')
    const time = f.dateTime(node.last_seen_at)
    return node.last_address
      ? t('settings.computers.lastSeenFrom', { time, address: node.last_address })
      : t('settings.computers.lastSeen', { time })
  }
}

function OnlineBadge({ node }: { node: ComputerNode }) {
  const t = useT()
  return node.online ? (
    <Badge tone="success">{t('settings.computers.online')}</Badge>
  ) : (
    <Badge tone="neutral">{t('settings.computers.offline')}</Badge>
  )
}

function useSubmit(refresh?: () => void) {
  const action = useAction()
  const inflight = useRef(false)
  const [mine] = useState(() => sameLogin())
  const submit = async (change: () => Promise<unknown>, forgotten?: (e: unknown) => boolean): Promise<boolean> => {
    if (inflight.current || !mine()) return false
    inflight.current = true
    let dropped = false
    const quietly = (e: unknown) => {
      if (!mine()) return
      if (e instanceof ApiError && e.code === 'nodes_off') refresh?.()
      if (forgotten?.(e)) {
        dropped = true
        return
      }
      throw e
    }
    try {
      return (await action.run(() => change().catch(quietly))) && mine() && !dropped
    } finally {
      inflight.current = false
    }
  }
  return { busy: action.busy, error: action.error, submit }
}

export function ComputersTab({
  user,
  workspaces,
  hasPassword,
}: {
  user: number
  workspaces: Workspace[]
  hasPassword: boolean
}) {
  const t = useT()
  const f = useFormat()
  const nodes = useLoad(() => api<NodeList>('/api/me/nodes', { headers: forAccount(user) }), [])
  const rows = nodes.data?.nodes
  const { computers, nameOf } = useComputersHere(rows ?? [])
  const [open, setOpen] = useState<Open | null>(null)
  const [checked, setChecked] = useState<Record<number, ComputerDoctor>>({})
  const [pairingUntil, setPairingUntil] = useState(0)
  const action = useAction()
  const [confirmDialog, confirm, dismissConfirm] = useConfirm()
  const [asking, setAsking] = useState(false)
  const loginAtOpen = useRef<(() => boolean) | null>(null)
  const show = (what: Open) => {
    loginAtOpen.current = sameLogin()
    setOpen(what)
  }
  const names = new Map(workspaces.map((w) => [w.id, w.name]))
  const off = nodes.data?.workspaces_off ?? []
  const connection = useConnection()

  useEffect(() => {
    if (rows) settleHere(rows)
  }, [rows])

  useEffect(() => {
    if (!pairingUntil) return
    const mine = sameLogin()
    const timer = window.setInterval(() => {
      if (!mine()) {
        setPairingUntil(0)
        return
      }
      nodes.reload()
      if (Date.now() >= pairingUntil) setPairingUntil(0)
    }, 5000)
    return () => window.clearInterval(timer)
  }, [pairingUntil, nodes.reload])

  useEffect(() => {
    if (!open && !asking) return
    const sameAsOpened = loginAtOpen.current ?? sameLogin()
    const check = () => {
      if (sameAsOpened()) return
      setOpen(null)
      dismissConfirm()
    }
    window.addEventListener('storage', check)
    const stop = onSessionChange(check)
    return () => {
      window.removeEventListener('storage', check)
      stop()
    }
  }, [open, asking, dismissConfirm])
  const close = () => {
    setOpen(null)
    nodes.reload()
  }
  const remove = async (node: ComputerNode) => {
    const mine = sameLogin()
    loginAtOpen.current = mine
    setAsking(true)
    let yes = false
    try {
      yes = await confirm({
        title: t(node.confirmed ? 'settings.computers.removeQuestion' : 'settings.computers.rejectQuestion', {
          name: node.name,
        }),
        body: t(node.confirmed ? 'settings.computers.removeHelp' : 'settings.computers.rejectHelp'),
        confirmLabel: t(node.confirmed ? 'settings.computers.remove' : 'settings.computers.reject'),
        tone: 'danger',
      })
    } finally {
      setAsking(false)
    }
    if (!yes || !mine()) return
    const removed = await action.run(() =>
      api(`/api/me/nodes/${node.id}`, { method: 'DELETE' }).catch((e: unknown) => {
        if (mine()) throw e
      }),
    )
    if (removed && mine()) nodes.reload()
  }

  const inApp = inDesktopApp()
  const pairButton = (
    <>
      {inApp && (
        <Button variant="primary" onClick={() => show({ kind: 'pair', here: true })}>
          {t('settings.computers.connect.action')}
        </Button>
      )}
      <Button variant={inApp ? 'secondary' : 'primary'} icon="plus" onClick={() => show({ kind: 'pair', here: false })}>
        {t(inApp ? 'settings.computers.connect.another' : 'settings.computers.pair')}
      </Button>
    </>
  )
  return (
    <SettingsTab
      title={t('settings.tabs.computers')}
      help={t('settings.help.computers')}
      actions={
        <>
          <Button onClick={nodes.reload} loading={nodes.loading === true}>
            {t('settings.computers.refresh')}
          </Button>
          {pairButton}
        </>
      }
    >
      <Alert error={nodes.error ?? action.error} />
      {!nodes.data && !nodes.error && <Loading />}
      {rows?.length === 0 && (
        <EmptyState title={t('settings.computers.none')} actions={pairButton}>
          {t(inApp ? 'settings.computers.connect.noneHelp' : 'settings.computers.noneHelp')}
        </EmptyState>
      )}
      {rows && rows.length > 0 && (
        <Panel>
          <Rows label={t('settings.computers.yours')}>
            {computers.map((node) => {
              const served = node.workspaces.map((id) => names.get(id)).filter((n): n is string => n !== undefined)
              return (
                <Row
                  key={node.id}
                  actionsBelow
                  title={<span className="computers-name">{nameOf(node)}</span>}
                  detail={
                    <Details
                      className="computers-detail"
                      items={[
                        <Details key="machine" items={[node.os, node.version, node.address]} />,
                        node.install === 'user' && t('settings.computers.installUser'),
                        node.behind &&
                          t(
                            node.install === 'user'
                              ? 'settings.computers.behindUser'
                              : 'settings.computers.behindProtected',
                          ),
                        t('settings.computers.pairedAt', { time: f.dateTime(node.created_at) }),
                        node.confirmed
                          ? served.length > 0
                            ? t('settings.computers.serves', { list: f.list(served) })
                            : t('settings.computers.servesNone')
                          : `${t('settings.computers.phrase')} ${node.phrase}`,
                        node.confirmed && connection(node),
                      ]}
                    />
                  }
                  status={
                    node.confirmed ? (
                      <OnlineBadge node={node} />
                    ) : (
                      <Badge tone="warning">{t('settings.computers.waiting')}</Badge>
                    )
                  }
                  actions={
                    <>
                      {node.confirmed ? (
                        <>
                          <Act node={node} word="workspaces" onClick={() => show({ kind: 'workspaces', node })} />
                          <Act node={node} word="folders" onClick={() => show({ kind: 'folders', node })} />
                          <Act node={node} word="terminal" onClick={() => show({ kind: 'terminal', node })} />
                          <Act node={node} word="models" onClick={() => show({ kind: 'models', node })} />
                          <Act node={node} word="checks" onClick={() => show({ kind: 'checks', node })} />
                        </>
                      ) : (
                        <Act node={node} word="review" primary onClick={() => show({ kind: 'review', node })} />
                      )}
                      <Act node={node} word="rename" onClick={() => show({ kind: 'rename', node })} />
                      <Act
                        node={node}
                        word={node.confirmed ? 'remove' : 'reject'}
                        disabled={action.busy}
                        onClick={() => remove(node)}
                      />
                    </>
                  }
                >
                  {node.confirmed && node.online && (
                    <ComputerActivity node={node} user={user} onOffline={nodes.reload} />
                  )}
                </Row>
              )
            })}
          </Rows>
        </Panel>
      )}
      {rows?.some((node) => node.confirmed) && <ComputerJobs user={user} />}
      {open?.kind === 'pair' &&
        (hasPassword ? (
          <PairDialog here={open.here} known={rows} onClose={close} onMade={setPairingUntil} />
        ) : (
          <NoPasswordDialog onClose={close} />
        ))}
      {open?.kind === 'review' && (
        <ReviewDialog node={open.node} all={workspaces} off={off} refresh={nodes.reload} onClose={close} />
      )}
      {open?.kind === 'rename' && <RenameDialog node={open.node} onClose={close} />}
      {open?.kind === 'workspaces' && (
        <WorkspacesDialog node={open.node} all={workspaces} off={off} refresh={nodes.reload} onClose={close} />
      )}
      {open?.kind === 'folders' && <ComputerFolders node={open.node} user={user} onClose={close} />}
      {open?.kind === 'terminal' && <ComputerTerminal node={open.node} user={user} onClose={close} />}
      {open?.kind === 'models' && <ComputerModels node={open.node} user={user} onClose={close} />}
      {open?.kind === 'checks' && (
        <ComputerChecks
          node={{ ...open.node, doctor: newer(checked[open.node.id], open.node.doctor) }}
          user={user}
          onChecked={(doctor) => setChecked((all) => ({ ...all, [open.node.id]: doctor }))}
          onClose={close}
        />
      )}
      {confirmDialog}
    </SettingsTab>
  )
}

function Act({
  node,
  word,
  primary = false,
  disabled = false,
  onClick,
}: {
  node: ComputerNode
  word: 'workspaces' | 'folders' | 'terminal' | 'models' | 'checks' | 'review' | 'rename' | 'remove' | 'reject'
  primary?: boolean
  disabled?: boolean
  onClick: () => void
}) {
  const t = useT()
  const text =
    word === 'checks' || word === 'terminal' || word === 'models'
      ? t(`settings.computers.${word}.action`)
      : t(`settings.computers.${word}`)
  return (
    <Button
      size="sm"
      variant={primary ? 'primary' : 'ghost'}
      aria-label={t('common.labelFor', { label: text, name: node.name })}
      disabled={disabled}
      onClick={onClick}
    >
      {text}
    </Button>
  )
}

function FormDialog({
  title,
  submitLabel,
  ready,
  busy,
  error,
  onSubmit,
  onClose,
  children,
}: {
  title: string
  submitLabel: string
  ready: boolean
  busy: boolean
  error: string | null
  onSubmit: () => void
  onClose: () => void
  children: ReactNode
}) {
  const t = useT()
  const formId = useId()
  const close = () => {
    if (!busy) onClose()
  }
  return (
    <Dialog
      open
      onClose={close}
      title={title}
      actions={
        <>
          <Button onClick={close} disabled={busy}>
            {t('common.cancel')}
          </Button>
          <Button type="submit" form={formId} variant="primary" loading={busy} disabled={!ready}>
            {submitLabel}
          </Button>
        </>
      }
    >
      <form
        id={formId}
        className="settings-form"
        onSubmit={(e: FormEvent) => {
          e.preventDefault()
          onSubmit()
        }}
      >
        {children}
        <FormError error={error} />
      </form>
    </Dialog>
  )
}

const BUILD_GUIDE = 'https://github.com/taskto-ai/taskto#development'
const NODE_REQUIREMENTS =
  'https://github.com/taskto-ai/taskto/blob/main/docs/paired-computers.md#install-and-uninstall-linux-systemd'

function SetupGuide() {
  const t = useT()
  return (
    <p className="settings-muted">
      {t.rich('settings.computers.installGuide', {
        build: (
          <a key="build" href={BUILD_GUIDE} target="_blank" rel="noreferrer">
            {t('settings.computers.installGuideLink')}
          </a>
        ),
        requirements: (
          <a key="requirements" href={NODE_REQUIREMENTS} target="_blank" rel="noreferrer">
            {t('settings.computers.requirementsLink')}
          </a>
        ),
      })}
    </p>
  )
}

export function NoPasswordDialog({ onClose }: { onClose: () => void }) {
  const t = useT()
  return (
    <Dialog
      open
      onClose={onClose}
      title={t('settings.computers.noPasswordTitle')}
      actions={<Button onClick={onClose}>{t('common.close')}</Button>}
    >
      <p className="settings-text">{t('settings.computers.noPassword')}</p>
    </Dialog>
  )
}

function ConnectHere({ made, onAsk, onClose }: { made: NodePairing; onAsk: () => void; onClose: () => void }) {
  const t = useT()
  const f = useFormat()
  const [asked, setAsked] = useState(false)
  return (
    <Dialog
      open
      onClose={onClose}
      title={t('settings.computers.connect.action')}
      actions={<Button onClick={onClose}>{t('settings.computers.done')}</Button>}
    >
      <div className="settings-form">
        <p className="settings-text">{t('settings.computers.connect.ready', { time: f.time(made.expires_at) })}</p>
        <div>
          <ButtonLink
            plain
            variant="primary"
            href={pairLink(window.location.origin, made.code)}
            onClick={() => {
              onAsk()
              setAsked(true)
            }}
          >
            {t('settings.computers.connect.open')}
          </ButtonLink>
        </div>
        <p className="settings-text" role="status">
          {asked && t('settings.computers.connect.asked')}
        </p>
        <Disclosure look="text" summary={t('settings.computers.connect.trouble')}>
          <p className="settings-muted">{t('settings.computers.connect.byHand', { server: window.location.origin })}</p>
          <div className="computers-code">
            <code>{made.code}</code>
            <CopyButton text={made.code} name={t('settings.computers.codeName')} />
          </div>
        </Disclosure>
      </div>
    </Dialog>
  )
}

export function PairDialog({
  here,
  known,
  onClose,
  onMade,
}: {
  here: boolean
  known?: ComputerNode[]
  onClose: () => void
  onMade: (until: number) => void
}) {
  const t = useT()
  const f = useFormat()
  const reauth = useReauth()
  const action = useSubmit()
  const [made, setMade] = useState<NodePairing | null>(null)
  const [expired, setExpired] = useState(false)
  useEffect(() => {
    if (!made) return
    const timer = setTimeout(
      () => {
        setMade(null)
        setExpired(true)
      },
      Math.max(new Date(made.expires_at).getTime() - Date.now(), 0),
    )
    return () => clearTimeout(timer)
  }, [made])

  if (made && here) {
    const ask = () => {
      if (known) expectHere(known, new Date(made.expires_at).getTime())
    }
    return <ConnectHere made={made} onAsk={ask} onClose={onClose} />
  }
  if (made) {
    const server = `--server ${window.location.origin} --code ${made.code}`
    const pair = `sudo taskto node pair ${server}`
    const userCommands = `taskto node pair ${server}\ntaskto node serve`
    const download = 'https://github.com/taskto-ai/taskto/releases/latest/download'
    const installer = [
      `curl -fsSLO ${download}/install-node.sh &&`,
      `curl -fsSLO ${download}/SHA256SUMS &&`,
      '[ "$(grep -c \' install-node.sh$\' SHA256SUMS)" = 1 ] &&',
      "grep ' install-node.sh$' SHA256SUMS | shasum -a 256 -c - &&",
      `sh install-node.sh ${server}`,
    ].join('\n')
    return (
      <Dialog
        open
        onClose={onClose}
        title={t('settings.computers.codeTitle')}
        actions={<Button onClick={onClose}>{t('settings.computers.done')}</Button>}
      >
        <div className="settings-form">
          <p className="settings-text">{t('settings.computers.codeHelp', { time: f.time(made.expires_at) })}</p>
          <div className="computers-code" role="status">
            <code>{made.code}</code>
            <CopyButton text={made.code} name={t('settings.computers.codeName')} />
          </div>
          <p className="settings-muted">{t('settings.computers.connect.byHand', { server: window.location.origin })}</p>
          <SetupGuide />
          <p className="settings-muted">{t('settings.computers.installerCommands')}</p>
          <pre className="computers-commands">
            <code>{installer}</code>
          </pre>
          <CopyButton text={installer} name={t('settings.computers.installerCommandName')} />
          <p className="settings-muted">{t('settings.computers.userCommands')}</p>
          <pre className="computers-commands">
            <code>{userCommands}</code>
          </pre>
          <CopyButton text={userCommands} name={t('settings.computers.userCommandName')} />
          <p className="settings-muted">{t('settings.computers.protectedCommands')}</p>
          <pre className="computers-commands">
            <code>{`sudo taskto node install\n${pair}`}</code>
          </pre>
          <CopyButton text={pair} name={t('settings.computers.commandName')} />
          <p className="settings-muted">{t('settings.computers.codeNext')}</p>
        </div>
      </Dialog>
    )
  }
  return (
    <FormDialog
      title={t(here ? 'settings.computers.connect.action' : 'settings.computers.pair')}
      submitLabel={t(here ? 'settings.computers.connect.next' : 'settings.computers.makeCode')}
      ready={reauth.ready}
      busy={action.busy}
      error={action.error}
      onClose={onClose}
      onSubmit={async () => {
        const body = reauth.take()
        let got: NodePairing | undefined
        const ok = await action.submit(async () => {
          got = await api<NodePairing>('/api/me/nodes/pairing', { method: 'POST', body })
        })
        if (ok && got) {
          setExpired(false)
          setMade(got)
          onMade(new Date(got.expires_at).getTime())
        }
      }}
    >
      <Notice tone="warning" title={t('settings.computers.consentTitle')}>
        {t('settings.computers.consent')}
        <Disclosure look="text" summary={t('settings.computers.consentMore')}>
          <p>{t('settings.computers.consentDetails')}</p>
        </Disclosure>
      </Notice>
      {expired && <Notice tone="warning">{t('settings.computers.expired')}</Notice>}
      {!here && <SetupGuide />}
      <p className="settings-text">{t(here ? 'settings.computers.connect.askAgain' : 'settings.computers.askAgain')}</p>
      {reauth.fields}
    </FormDialog>
  )
}

function Picker({
  all,
  off,
  value,
  onChange,
}: {
  all: Workspace[]
  off: number[]
  value: number[]
  onChange: (next: number[]) => void
}) {
  const t = useT()
  return (
    <fieldset className="computers-picker">
      <legend className="settings-muted">{t('settings.computers.workspacesGroup')}</legend>
      {all.map((w) => (
        <Checkbox
          key={w.id}
          label={off.includes(w.id) ? t('settings.computers.workspaceOff', { name: w.name }) : w.name}
          checked={value.includes(w.id) && !off.includes(w.id)}
          disabled={off.includes(w.id)}
          onChange={(e) => onChange(e.target.checked ? [...value, w.id] : value.filter((id) => id !== w.id))}
        />
      ))}
    </fieldset>
  )
}

type DialogProps = {
  node: ComputerNode
  all: Workspace[]
  off: number[]
  asked?: number
  refresh: () => void
  onClose: () => void
  onDone?: () => void
}

const withAsked = (chosen: number[], asked: number | undefined, off: number[]) =>
  asked === undefined || chosen.includes(asked) || off.includes(asked) ? chosen : [...chosen, asked]

export function ReviewDialog({ node, all, off, asked, refresh, onClose, onDone = onClose }: DialogProps) {
  const t = useT()
  const reauth = useReauth()
  const action = useSubmit(refresh)
  const [chosen, setChosen] = useState<number[]>(() => withAsked([], asked, off))
  return (
    <FormDialog
      title={t('settings.computers.reviewTitle', { name: node.name })}
      submitLabel={t('settings.computers.confirm')}
      ready={reauth.ready}
      busy={action.busy}
      error={action.error}
      onClose={onClose}
      onSubmit={async () => {
        const body = { ...reauth.take(), workspaces: chosen.filter((id) => !off.includes(id)) }
        if (await action.submit(() => api(`/api/me/nodes/${node.id}/confirm`, { method: 'POST', body }))) onDone()
      }}
    >
      <p className="settings-text">
        {t.rich('settings.computers.compare', { phrase: <strong key="p">{node.phrase}</strong> })}
      </p>
      <p className="settings-muted">
        <Details items={[node.os, node.version, node.address]} />
      </p>
      {node.install === 'user' && (
        <Notice tone="warning" title={t('settings.computers.userModeTitle')}>
          <p>{t('settings.computers.userMode')}</p>
          <p>{t('settings.computers.userModeOffline')}</p>
          <p>{t('settings.computers.userModeAllowAll')}</p>
        </Notice>
      )}
      {node.os === 'windows' && (
        <Notice tone="warning" title={t('settings.computers.windowsElevationTitle')}>
          <p>{t('settings.computers.windowsElevation')}</p>
        </Notice>
      )}
      <Picker all={all} off={off} value={chosen} onChange={setChosen} />
      <p className="settings-muted">{t('settings.computers.noneChosen')}</p>
      {reauth.fields}
    </FormDialog>
  )
}

export function WorkspacesDialog({ node, all, off, asked: wanted, refresh, onClose, onDone = onClose }: DialogProps) {
  const t = useT()
  const connection = useConnection()
  const reauth = useReauth()
  const action = useSubmit(refresh)
  const [chosen, setChosen] = useState(() => withAsked(node.workspaces, wanted, off))
  const [asked, setAsked] = useState(false)
  const sent = chosen.filter((id) => !off.includes(id))
  const adds = asked || sent.some((id) => !node.workspaces.includes(id))
  const latest = useRef(chosen)
  latest.current = chosen
  const challengeFor = (sent: number[]) => (e: unknown) => {
    if (!(e instanceof ApiError && e.code === 'current_password_required')) return false
    if (latest.current !== sent) return true
    setAsked(true)
    return false
  }
  return (
    <FormDialog
      title={t('settings.computers.workspacesTitle', { name: node.name })}
      submitLabel={t('settings.computers.save')}
      ready={!adds || reauth.ready}
      busy={action.busy}
      error={action.error}
      onClose={onClose}
      onSubmit={async () => {
        const body = adds ? { workspaces: sent, ...reauth.take() } : { workspaces: sent }
        if (
          await action.submit(
            () => api(`/api/me/nodes/${node.id}/workspaces`, { method: 'PUT', body }),
            challengeFor(chosen),
          )
        )
          onDone()
      }}
    >
      <p className="settings-muted">
        <Details
          items={[node.online ? t('settings.computers.online') : t('settings.computers.offline'), connection(node)]}
        />
      </p>
      <Picker
        all={all}
        off={off}
        value={chosen}
        onChange={(next) => {
          setChosen(next)
          setAsked(false)
          reauth.clear()
        }}
      />
      {adds && (
        <>
          <p className="settings-text">{t('settings.computers.askAgainWorkspaces')}</p>
          {reauth.fields}
        </>
      )}
    </FormDialog>
  )
}

function RenameDialog({ node, onClose }: { node: ComputerNode; onClose: () => void }) {
  const t = useT()
  const action = useSubmit()
  const [name, setName] = useState(node.name)
  return (
    <FormDialog
      title={t('settings.computers.renameTitle', { name: node.name })}
      submitLabel={t('settings.computers.save')}
      ready={name.trim() !== ''}
      busy={action.busy}
      error={action.error}
      onClose={onClose}
      onSubmit={async () => {
        if (await action.submit(() => api(`/api/me/nodes/${node.id}`, { method: 'PATCH', body: { name } }))) onClose()
      }}
    >
      <Field label={t('settings.computers.name')} required>
        <Input value={name} onChange={(e) => setName(e.target.value)} maxLength={200} autoComplete="off" />
      </Field>
    </FormDialog>
  )
}
