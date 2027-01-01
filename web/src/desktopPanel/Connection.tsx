import { type FormEvent, useEffect, useState } from 'react'
import { useFormat } from '../i18n'
import type { BadgeTone } from '../ui/Badge'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { EmptyState } from '../ui/EmptyState'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { AgentName } from '../ui/providerMarks/ProviderMark'
import { Row, Rows } from '../ui/Rows'
import type { Bridge, Overview, RunningItem, Service } from './bridge'
import { usePanelT } from './i18n'
import { ActionError, errorText, Section, useAct } from './parts'

const TUNNELS = {
  connected: 'success',
  connecting: 'info',
  retrying: 'info',
  no_workspaces: 'warning',
  revoked: 'danger',
  record_unusable: 'danger',
  account_disabled: 'danger',
  protocol: 'danger',
} as const

type Tunnel = keyof typeof TUNNELS
export type ServiceView = Service | 'loading' | 'unknown'
export interface Connecting {
  server: string
  link: boolean
}
export type StateWord =
  | Tunnel
  | 'outside'
  | 'paused'
  | 'refusing'
  | 'stopped'
  | 'stopping'
  | 'failed'
  | 'starting'
  | 'unpaired'
  | 'loading'
  | 'unknown'

const HELP = ['no_workspaces', 'revoked', 'record_unusable', 'account_disabled', 'protocol'] as const
const NEEDS_UNPAIR: readonly StateWord[] = ['revoked', 'record_unusable']
const UNPAIR_COMMAND = 'taskto node unpair'

export function stateOf(view: Overview, service: ServiceView): { word: StateWord; tone: BadgeTone } {
  if (service === 'user' || service === 'protected') return { word: 'outside', tone: 'neutral' }
  if (service !== 'none' && view.client === 'stopped') return { word: service, tone: 'neutral' }
  if (view.client === 'failed') return { word: 'failed', tone: 'danger' }
  if (view.client === 'stopping') return { word: 'stopping', tone: 'neutral' }
  if (view.client === 'stopped') return { word: view.paired ? 'stopped' : 'unpaired', tone: 'neutral' }
  if (view.tunnel === '') return { word: 'starting', tone: 'info' }
  if (view.tunnel === 'unpaired') return { word: 'unpaired', tone: 'neutral' }
  if (!Object.hasOwn(TUNNELS, view.tunnel)) return { word: 'unknown', tone: 'neutral' }
  const word = view.tunnel as Tunnel
  if (word === 'connected' && view.refuses !== '') return { word: 'refusing', tone: 'danger' }
  if (word === 'connected' && view.activity?.paused) return { word: 'paused', tone: 'neutral' }
  return { word, tone: TUNNELS[word] }
}

export function useStop(bridge: Bridge, view: Overview) {
  const t = usePanelT()
  const [dialog, confirm] = useConfirm()
  const running = view.activity?.running ?? []
  const jobs = running.filter((item) => item.kind === 'job').length
  const ending = running.length - jobs
  const ends = ending > 0 && t('panel.connection.stopText', { count: ending })
  const goesOn = jobs > 0 && t(`panel.connection.${ends ? 'stopAlsoJobs' : 'stopJobs'}`, { count: jobs })
  const ask = (title: string, confirmLabel: string, said: (string | false)[]) => {
    const texts = said.filter((text) => text !== false)
    if (texts.length === 0) return Promise.resolve(true)
    const body = (
      <div className="desktop-panel-notices">
        {texts.map((text) => (
          <p key={text} className="desktop-panel-text">
            {text}
          </p>
        ))}
      </div>
    )
    return confirm({ title, body, confirmLabel, tone: 'danger' })
  }
  return {
    dialog,
    ends: ending > 0,
    mayStop: () => ask(t('panel.connection.stopTitle'), t('panel.connection.stop'), [ends, goesOn]),
    mayRestart: () => ask(t('panel.settings.restartTitle'), t('panel.settings.restartNow'), [ends]),
    stop: () => bridge.stop(ending > 0),
  }
}

function usePairingOff(bridge: Bridge, server: string) {
  const [asked, setAsked] = useState(server)
  const [off, setOff] = useState('')
  useEffect(() => {
    if (asked === '') return
    let current = true
    const tell = (found: boolean) => {
      if (current) setOff(found ? asked : '')
    }
    bridge.pairingOff(asked).then(tell, () => tell(false))
    return () => {
      current = false
    }
  }, [bridge, asked])
  return { off, ask: setAsked }
}

function PairForm({
  act,
  bridge,
  server,
  onPaired,
  onConnecting,
  refresh,
}: {
  act: ReturnType<typeof useAct>
  bridge: Bridge
  server: string
  onPaired: (phrase: string) => void
  onConnecting: (connecting: Connecting | null) => void
  refresh: () => Promise<void>
}) {
  const t = usePanelT()
  const saving = useAct()
  const [saved, setSaved] = useState<string | null>(null)
  const [address, setAddress] = useState<string | null>(null)
  const [code, setCode] = useState('')
  const typed = (address ?? server).trim()
  const { off, ask } = usePairingOff(bridge, server)
  const refused = act.error instanceof Error && act.error.message === 'pairing_off'
  const pair = async (e: FormEvent) => {
    e.preventDefault()
    if (act.busy) return
    onConnecting({ server: typed, link: false })
    await act.run(async () => {
      onPaired(await bridge.pair(typed, code.trim()))
      setCode((now) => (now === code ? '' : now))
    })
    await refresh()
    onConnecting(null)
  }
  const save = async (e: FormEvent) => {
    e.preventDefault()
    const done = await saving.run(() => bridge.setServer(typed))
    setSaved(done ? typed : null)
    ask(typed)
    await refresh()
  }
  return (
    <>
      <form className="desktop-panel-form" onSubmit={save}>
        <Field label={t('panel.connection.server')} hint={t('panel.connection.serverHint')} required>
          <Input
            type="url"
            value={address ?? server}
            onChange={(e) => setAddress(e.target.value)}
            onBlur={() => ask(typed)}
            autoComplete="off"
            spellCheck={false}
          />
        </Field>
        <Button type="submit" loading={saving.busy} disabled={typed === ''}>
          {t('panel.connection.saveServer')}
        </Button>
      </form>
      {off !== '' && off === typed && !refused && (
        <Notice tone="warning" title={t('panel.connection.pairingOffTitle')}>
          {t('panel.errors.pairing_off')}
        </Notice>
      )}
      <ActionError error={saving.error} />
      {saved === typed && (
        <Notice tone="success">
          {t(off === typed ? 'panel.connection.savedWindow' : 'panel.connection.savedServer')}
        </Notice>
      )}
      <details className="desktop-panel-code">
        <summary>{t('panel.connection.withCode')}</summary>
        <form className="desktop-panel-form" onSubmit={pair}>
          <Field label={t('panel.connection.code')} hint={t('panel.connection.codeHint')} required>
            <Input value={code} onChange={(e) => setCode(e.target.value)} autoComplete="off" spellCheck={false} />
          </Field>
          <Button type="submit" loading={act.busy}>
            {t('panel.connection.pair')}
          </Button>
        </form>
      </details>
    </>
  )
}

export function Connection({
  bridge,
  view,
  service,
  explained,
  connecting,
  onConnecting,
  onPaired,
  refresh,
}: {
  bridge: Bridge
  view: Overview
  service: ServiceView
  explained: string
  connecting: Connecting | null
  onConnecting: (connecting: Connecting | null) => void
  onPaired: (phrase: string) => void
  refresh: () => Promise<void>
}) {
  const t = usePanelT()
  const act = useAct()
  const { word } = stateOf(view, service)
  const { dialog, mayStop, stop } = useStop(bridge, view)
  const on = view.client === 'running' || view.client === 'stopping'
  const unsure = service === 'loading' || service === 'unknown'
  const idle = !view.paired && connecting === null
  const help = HELP.find((known) => known === word)
  const toggle = async () => {
    if (on && !(await mayStop())) return
    await act.run(() => (on ? stop() : bridge.start()))
    await refresh()
  }
  return (
    <Section
      title={t('panel.connection.title')}
      actions={
        view.paired &&
        connecting === null &&
        (service === 'none' || (unsure && on)) && (
          <Button icon={on ? 'stop' : 'play'} loading={act.busy || view.client === 'stopping'} onClick={toggle}>
            {t(on ? 'panel.connection.stop' : 'panel.connection.start')}
          </Button>
        )
      }
    >
      {dialog}
      {view.paired && (
        <p className="desktop-panel-text">
          {view.server
            ? t('panel.connection.pairedWith', { server: view.server })
            : t('panel.connection.pairedUnknown')}
        </p>
      )}
      {view.paired && word === 'stopped' && <p className="desktop-panel-help">{t('panel.connection.stoppedHelp')}</p>}
      {word === 'failed' && (
        <Notice tone="danger" title={t('panel.connection.failedTitle')}>
          {view.problem && (
            <p className="desktop-panel-text desktop-panel-said">{errorText(t, new Error(view.problem))}</p>
          )}
          <p className="desktop-panel-text">{t('panel.connection.failedText')}</p>
        </Notice>
      )}
      {word !== 'failed' && view.problem && view.problem !== explained && (
        <Notice tone="danger" title={t('panel.connection.problem')}>
          <span className="desktop-panel-said">{errorText(t, new Error(view.problem))}</span>
        </Notice>
      )}
      {help && (
        <Notice tone={help === 'no_workspaces' ? 'info' : 'danger'} title={t(`panel.state.${help}`)}>
          {t(`panel.stateHelp.${help}`)}
          {NEEDS_UNPAIR.includes(word) && <code className="desktop-panel-command">{UNPAIR_COMMAND}</code>}
        </Notice>
      )}
      <ActionError error={act.error} />
      {connecting?.link && <p className="desktop-panel-text">{t('panel.connection.waiting')}</p>}
      {unsure && !on && <p className="desktop-panel-text">{t(`panel.connection.${service}`)}</p>}
      {idle && service === 'none' && view.pending !== '' && (
        <p className="desktop-panel-text">{t('panel.connection.answerFirst')}</p>
      )}
      {((idle && service === 'none' && view.pending === '') || connecting?.link === false) && (
        <PairForm
          act={act}
          bridge={bridge}
          server={view.server}
          onPaired={onPaired}
          onConnecting={onConnecting}
          refresh={refresh}
        />
      )}
    </Section>
  )
}

const REFUSALS = ['passwordless', 'rules', 'uac', 'account', 'unchecked'] as const
const MAY_END: string[] = ['passwordless', 'unchecked']

const KINDS = ['turn', 'job', 'sign_in', 'terminal', 'browser', 'model'] as const
const AGENTS: string[] = ['claude', 'codex', 'grok', 'opencode']
const NAMES = [
  'claude',
  'codex',
  'grok',
  'opencode',
  'ollama',
  'lmstudio',
  'other',
  'personal',
  'testing',
  'sign_in',
] as const

function RunningRow({ item }: { item: RunningItem }) {
  const t = usePanelT()
  const f = useFormat()
  const kind = KINDS.find((known) => known === item.kind) ?? 'other'
  const name = NAMES.find((known) => known === item.name)
  return (
    <Row
      title={t(`panel.work.kind.${kind}`)}
      detail={
        name && AGENTS.includes(name) ? (
          <AgentName cli={name}>{t(`panel.work.name.${name}`)}</AgentName>
        ) : (
          name && t(`panel.work.name.${name}`)
        )
      }
      status={
        item.since > 0 && (
          <span className="desktop-panel-hint">{t('panel.work.since', { time: f.dateTime(item.since) })}</span>
        )
      }
    />
  )
}

function numbered(items: RunningItem[]): [string, RunningItem][] {
  const seen = new Map<string, number>()
  return items.map((item) => {
    const name = `${item.kind} ${item.name} ${item.since}`
    const count = (seen.get(name) ?? 0) + 1
    seen.set(name, count)
    return [`${name} ${count}`, item]
  })
}

export function Work({ bridge, view, refresh }: { bridge: Bridge; view: Overview; refresh: () => Promise<void> }) {
  const t = usePanelT()
  const act = useAct()
  const doing = view.activity
  const why = REFUSALS.find((known) => known === view.refuses) ?? 'other'
  const pause = async () => {
    await act.run(() => bridge.setPaused(!doing?.paused))
    await refresh()
  }
  return (
    <Section
      title={t('panel.work.title')}
      actions={
        doing && (
          <Button icon={doing.paused ? 'play' : undefined} loading={act.busy} onClick={pause}>
            {t(doing.paused ? 'panel.work.resume' : 'panel.work.pause')}
          </Button>
        )
      }
    >
      {view.refuses !== '' && (
        <Notice tone="danger" title={t('panel.work.refusesTitle')}>
          <p className="desktop-panel-text">{t(`panel.work.refuses.${why}`)}</p>
          {why !== 'rules' && (
            <p className="desktop-panel-text">
              {t(MAY_END.includes(why) ? 'panel.work.refusesMayEnd' : 'panel.work.refusesText')}
            </p>
          )}
        </Notice>
      )}
      {doing?.paused && <Notice tone="warning">{t('panel.work.paused')}</Notice>}
      <ActionError error={act.error} />
      {doing && doing.running.length > 0 ? (
        <Panel>
          <Rows label={t('panel.work.title')}>
            {numbered(doing.running).map(([key, item]) => (
              <RunningRow key={key} item={item} />
            ))}
          </Rows>
        </Panel>
      ) : (
        <EmptyState title={t('panel.work.none')}>{t(doing ? 'panel.work.noneText' : 'panel.work.stopped')}</EmptyState>
      )}
    </Section>
  )
}
