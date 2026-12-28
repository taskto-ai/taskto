import { type FormEvent, Fragment, useEffect, useId, useRef } from 'react'
import {
  ApiError,
  api,
  type ComputerModel,
  type ComputerNode,
  computerPath,
  forAccount,
  type ComputerModels as Models,
} from '../api'
import { NodeCommand } from '../desk/TerminalCommand'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { sameLogin } from '../session'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Details } from '../ui/Details'
import { Dialog } from '../ui/Dialog'
import { Notice } from '../ui/Notice'
import { Row, Rows } from '../ui/Rows'
import { Alert, FormError, Loading, useAction } from './parts'
import { useReauth } from './useReauth'

const PROGRAMS = ['ollama', 'lmstudio', 'other'] as const

const COMMANDS = [
  { program: 'ollama', args: 'model set ollama' },
  { program: 'lmstudio', args: 'model set lmstudio' },
  { program: 'other', args: 'model set other --address 127.0.0.1:8080' },
] as const

const STATES = [
  'offered',
  'off',
  'offline',
  'unsupported',
  'paused',
  'unsafe',
  'program_unreachable',
  'program_key',
] as const

const TOOLS_OFF = ['unsupported', 'context_small', 'context_unknown'] as const

const MIN_TOOL_CONTEXT = 32_000

const canGrow = (m: ComputerModel) =>
  m.tools_off.startsWith('context_') && (m.context_max === null || m.context_max >= MIN_TOOL_CONTEXT)

function ModelRow({ model, other }: { model: ComputerModel; other: boolean }) {
  const t = useT()
  const f = useFormat()
  const why = model.tools_off ? (TOOLS_OFF.find((r) => r === model.tools_off) ?? 'unsupported') : null
  const known = [model.context, model.context_max].filter((n) => n !== null)
  const context = why === 'context_small' && known.length > 0 ? Math.min(...known) : model.context
  return (
    <Row
      title={
        <span className="computers-name" translate="no">
          {model.name}
        </span>
      }
      detail={
        <Details
          items={[
            context !== null && t('settings.computers.models.context', { size: f.number(context) }),
            model.images && t('settings.computers.models.images'),
            why &&
              (other && why !== 'context_small'
                ? t(`settings.computers.models.toolsOffOther.${why}`)
                : t(`settings.computers.models.toolsOff.${why}`, { min: f.number(MIN_TOOL_CONTEXT) })),
          ]}
        />
      }
      status={
        <Badge tone={why ? 'neutral' : 'success'}>
          {t(why ? 'settings.computers.models.noTools' : 'settings.computers.models.tools')}
        </Badge>
      }
    />
  )
}

export function ComputerModels({ node, user, onClose }: { node: ComputerNode; user: number; onClose: () => void }) {
  const t = useT()
  const formId = useId()
  const reauth = useReauth()
  const change = useAction()
  const inflight = useRef(false)
  const again = useRef(false)
  const path = `${computerPath(node.id)}/model`
  const headers = forAccount(user)
  const state = useLoad(async () => {
    const asked = again.current
    again.current = false
    const read = () => api<Models>(path, { headers })
    if (!asked) return read()
    return api<Models>(`${path}/refresh`, { method: 'POST', body: {}, headers }).catch((e: unknown) => {
      if (e instanceof ApiError && e.status === 409) return read()
      throw e
    })
  }, [path, user])
  const now = state.data
  const on = now?.on
  const offered = now?.computer === 'offered'
  const offering = on === false && offered
  const reading = state.loading === true
  const program = PROGRAMS.find((p) => p === now?.program)
  const programName = program ? t(`settings.computers.models.program.${program}`) : ''
  const said = STATES.find((s) => s === now?.computer) ?? 'unknown'
  const models = now?.models ?? []

  const formRef = useRef<HTMLFormElement>(null)
  const offRef = useRef<HTMLButtonElement>(null)
  const closeRef = useRef<HTMLButtonElement>(null)
  const turned = useRef(false)
  useEffect(() => {
    if (on === undefined || !turned.current) return
    turned.current = false
    const next = on ? offRef.current : (formRef.current?.querySelector('input') ?? closeRef.current)
    next?.focus()
  }, [on])

  const turn = async (to: boolean) => {
    if (inflight.current || (to && !reauth.ready)) return
    inflight.current = true
    const mine = sameLogin()
    const { password, code } = reauth.take()
    const init = to
      ? { method: 'PUT', body: { password, ...(code ? { code } : {}) }, headers }
      : { method: 'DELETE', headers }
    try {
      await change.run(async () => {
        await api(path, init)
        turned.current = true
      })
      if (mine()) state.reload()
    } finally {
      inflight.current = false
    }
  }
  const refresh = () => {
    again.current = on === true
    state.reload()
  }

  return (
    <Dialog
      open
      onClose={change.busy ? () => {} : onClose}
      title={t('settings.computers.models.title', { name: node.name })}
      actions={
        <>
          <Button onClick={refresh} loading={reading && now !== undefined} disabled={change.busy || reading}>
            {t('settings.computers.refresh')}
          </Button>
          <Button ref={closeRef} onClick={onClose} disabled={change.busy}>
            {t('settings.computers.done')}
          </Button>
          {offering && (
            <Button type="submit" form={formId} variant="primary" loading={change.busy} disabled={!reauth.ready}>
              {t('settings.computers.models.turnOn')}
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
          if (offering) void turn(true)
        }}
      >
        <p className="settings-text">{t('settings.computers.models.help')}</p>
        <Alert error={state.error} />
        {!now && !state.error && <Loading />}
        {now && (
          <Rows>
            <Row
              title={t('settings.computers.models.atComputer')}
              detail={t(`settings.computers.models.state.${said}.text`, {
                name: node.name,
                program: programName,
              })}
              status={
                <Badge tone={offered ? 'success' : said === 'off' ? 'neutral' : 'warning'} dot={offered}>
                  {t(`settings.computers.models.state.${said}.badge`)}
                </Badge>
              }
            >
              {said === 'off' && (
                <>
                  <p className="settings-text">{t('settings.computers.models.withoutApp', { name: node.name })}</p>
                  {COMMANDS.map(({ program, args }) => (
                    <Fragment key={program}>
                      {program === 'other' && (
                        <p className="settings-text">{t('settings.computers.models.otherCommand')}</p>
                      )}
                      <NodeCommand
                        node={node}
                        args={args}
                        name={t(`settings.computers.models.command.${program}`)}
                        explain={program === 'other'}
                      />
                    </Fragment>
                  ))}
                </>
              )}
            </Row>
            <Row
              title={t('settings.computers.models.inSettings')}
              detail={t(
                now.on
                  ? 'settings.computers.models.onHelp'
                  : offered
                    ? 'settings.computers.models.offHelp'
                    : 'settings.computers.models.notYet',
                { name: node.name },
              )}
              status={
                <Badge tone={now.on ? 'success' : 'neutral'} dot={now.on}>
                  {t(now.on ? 'settings.computers.models.on' : 'settings.computers.models.off')}
                </Badge>
              }
              actions={
                now.on && (
                  <Button
                    ref={offRef}
                    size="sm"
                    loading={change.busy}
                    disabled={change.busy}
                    onClick={() => void turn(false)}
                  >
                    {t('settings.computers.models.turnOff')}
                  </Button>
                )
              }
            />
          </Rows>
        )}
        {now?.on && node.workspaces.length === 0 && (
          <Notice tone="warning">{t('settings.computers.models.noWorkspace', { name: node.name })}</Notice>
        )}
        {offering && (
          <>
            <Notice tone="warning" title={t('settings.computers.models.consentTitle')}>
              <p>{t('settings.computers.models.consentKept')}</p>
              <p>{t('settings.computers.models.consentProgram', { name: node.name })}</p>
            </Notice>
            <p className="settings-text">{t('settings.computers.models.askAgain')}</p>
            {reauth.fields}
          </>
        )}
        <FormError error={change.error} />
        {now && offered && models.length === 0 && (
          <p className="settings-muted">{t('settings.computers.models.none', { program: programName })}</p>
        )}
        {models.length > 0 && (
          <>
            {!offered && <p className="settings-muted">{t('settings.computers.models.last')}</p>}
            <Rows label={t('settings.computers.models.list', { name: node.name })}>
              {models.map((model) => (
                <ModelRow key={model.id} model={model} other={program === 'other'} />
              ))}
            </Rows>
          </>
        )}
        {program === 'lmstudio' && <p className="settings-muted">{t('settings.computers.models.link')}</p>}
        {program === 'other' && (
          <p className="settings-muted">{t('settings.computers.models.cloud', { name: node.name })}</p>
        )}
        {program && models.some(program === 'other' ? (m) => m.tools_off !== '' : canGrow) && (
          <p className="settings-text">{t(`settings.computers.models.raise.${program}`, { name: node.name })}</p>
        )}
      </form>
    </Dialog>
  )
}
