import { type FormEvent, useEffect, useId, useRef } from 'react'
import {
  ApiError,
  api,
  type ComputerNode,
  computerPath,
  computerTerminalsPath,
  forAccount,
  type ComputerTerminal as OpenTerminal,
} from '../api'
import { accountName, blockedBy, HOME, readFolders, readTerminals, SIGN_IN } from '../desk/computerTerminals'
import { TerminalCommand } from '../desk/TerminalCommand'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { sameLogin } from '../session'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Details } from '../ui/Details'
import { Dialog } from '../ui/Dialog'
import { Notice } from '../ui/Notice'
import { Row, Rows } from '../ui/Rows'
import { Alert, FormError, Loading, useAction } from './parts'
import { useReauth } from './useReauth'

const STATES = ['on', 'off', 'offline', 'unsupported'] as const

function SwitchBadge({ state }: { state: string }) {
  const t = useT()
  const known = STATES.find((s) => s === state) ?? 'unknown'
  return (
    <Badge tone={known === 'on' ? 'success' : 'neutral'} dot={known === 'on'}>
      {t(`settings.computers.terminal.${known}`)}
    </Badge>
  )
}

export function ComputerTerminal({ node, user, onClose }: { node: ComputerNode; user: number; onClose: () => void }) {
  const t = useT()
  const f = useFormat()
  const formId = useId()
  const reauth = useReauth()
  const change = useAction()
  const ending = useAction()
  const inflight = useRef(false)
  const [confirmDialog, confirm] = useConfirm()
  const state = useLoad(() => readTerminals(node.id, user), [node.id, user])
  const folders = useLoad(() => readFolders(node.id, user), [node.id, user])
  const now = state.data
  const headers = forAccount(user)
  const busy = change.busy || ending.busy
  const formRef = useRef<HTMLFormElement>(null)
  const offRef = useRef<HTMLButtonElement>(null)
  const turned = useRef(false)
  const on = now?.on
  useEffect(() => {
    if (on === undefined || !turned.current) return
    turned.current = false
    if (on) offRef.current?.focus()
    else formRef.current?.querySelector('input')?.focus()
  }, [on])

  const turn = async (on: boolean) => {
    if (inflight.current || (on && !reauth.ready)) return
    inflight.current = true
    const mine = sameLogin()
    const { password, code } = reauth.take()
    const body = on ? { on, password, ...(code ? { code } : {}) } : { on }
    try {
      await change.run(async () => {
        await api(`${computerPath(node.id)}/terminal`, { method: 'PUT', body, headers })
        turned.current = true
      })
      if (mine()) state.reload()
    } finally {
      inflight.current = false
    }
  }
  const terminalName = ({ kind, folder, account }: OpenTerminal) => {
    if (kind === SIGN_IN) return t('desk.computerTerminal.signIn.listed', { account: accountName(t, account) })
    if (folder === HOME) return t('desk.computerTerminal.home')
    return folders.data?.find((x) => x.id === folder)?.label ?? t('settings.computers.terminal.unlisted')
  }
  const end = async (terminal: OpenTerminal) => {
    const mine = sameLogin()
    const yes = await confirm({
      title: t('settings.computers.terminal.endQuestion'),
      body: t('desk.computerTerminal.endWarning'),
      confirmLabel: t('settings.computers.terminal.end'),
      tone: 'danger',
    })
    if (!yes || !mine()) return
    await ending.run(() =>
      api(`${computerTerminalsPath(node.id)}/${terminal.id}`, { method: 'DELETE', headers }).catch((e: unknown) => {
        if (!(e instanceof ApiError && e.code === 'node_terminal_not_found')) throw e
      }),
    )
    if (mine()) state.reload()
  }

  return (
    <Dialog
      open
      onClose={busy ? () => {} : onClose}
      title={t('settings.computers.terminal.title', { name: node.name })}
      actions={
        <>
          <Button onClick={onClose} disabled={busy}>
            {t('settings.computers.done')}
          </Button>
          {now?.on === false && now.enabled && (
            <Button type="submit" form={formId} variant="primary" loading={change.busy} disabled={!reauth.ready}>
              {t('settings.computers.terminal.turnOn')}
            </Button>
          )}
        </>
      }
    >
      <form
        id={formId}
        ref={formRef}
        className="settings-form"
        onSubmit={(e: FormEvent) => {
          e.preventDefault()
          if (now?.on === false && now.enabled) void turn(true)
        }}
      >
        <p className="settings-text">{t('settings.computers.terminal.help')}</p>
        <Alert error={state.error ?? ending.error} />
        {!now && !state.error && <Loading />}
        {now && blockedBy(now) === 'server' && (
          <Notice tone="warning">{t('desk.computerTerminal.blocked.server')}</Notice>
        )}
        {now && (
          <Rows>
            <Row
              title={t('settings.computers.terminal.atComputer')}
              detail={t('settings.computers.terminal.atComputerHelp', { name: node.name })}
              status={<SwitchBadge state={now.computer} />}
            >
              {(now.computer === 'on' || now.computer === 'off') && (
                <TerminalCommand node={node} turn={now.computer === 'on' ? 'off' : 'on'} />
              )}
            </Row>
            <Row
              title={t('settings.computers.terminal.inSettings')}
              detail={now.on && t('settings.computers.terminal.turnOffHelp', { name: node.name })}
              status={<SwitchBadge state={now.on ? 'on' : 'off'} />}
              actions={
                now.on && (
                  <Button ref={offRef} size="sm" loading={change.busy} disabled={busy} onClick={() => void turn(false)}>
                    {t('settings.computers.terminal.turnOff')}
                  </Button>
                )
              }
            />
          </Rows>
        )}
        {now?.on && change.busy && <p role="status">{t('settings.computers.terminal.turningOff')}</p>}
        {now?.on === false && now.enabled && (
          <>
            <Notice tone="warning" title={t('settings.computers.terminal.consentTitle')}>
              <p>{t('settings.computers.terminal.consent', { name: node.name })}</p>
              <p>{t('settings.computers.terminal.consentServer')}</p>
              {node.os === 'darwin' && <p>{t('settings.computers.terminal.consentMac')}</p>}
            </Notice>
            <p className="settings-text">{t('settings.computers.terminal.askAgain')}</p>
            {reauth.fields}
          </>
        )}
        <FormError error={change.error} />
        {now?.on && now.terminals.length === 0 && (
          <p className="settings-muted">{t('settings.computers.terminal.none')}</p>
        )}
        {now && now.terminals.length > 0 && (
          <Rows label={t('settings.computers.terminal.list')}>
            {now.terminals.map((terminal) => (
              <Row
                key={terminal.id}
                title={<span className="computers-name">{terminalName(terminal)}</span>}
                detail={
                  <Details
                    items={[
                      t('settings.computers.terminal.opened', { time: f.dateTime(terminal.opened_at) }),
                      !terminal.attachable && t('settings.computers.terminal.otherSignIn'),
                    ]}
                  />
                }
                actions={
                  <Button
                    size="sm"
                    disabled={busy}
                    aria-label={t('common.labelFor', {
                      label: t('settings.computers.terminal.end'),
                      name: terminalName(terminal),
                    })}
                    onClick={() => void end(terminal)}
                  >
                    {t('settings.computers.terminal.end')}
                  </Button>
                }
              />
            ))}
          </Rows>
        )}
      </form>
      {confirmDialog}
    </Dialog>
  )
}
