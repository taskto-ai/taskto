import { useRef, useState } from 'react'
import { Badge, type BadgeTone } from '../ui/Badge'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { AgentMark } from '../ui/providerMarks/ProviderMark'
import { Row, Rows } from '../ui/Rows'
import { AGENT_NAMES, type Bridge, type LocalAgents as Found, type LocalAgent } from './bridge'
import { usePanelT } from './i18n'
import { ActionError, Loaded, Section, useAct, useReply } from './parts'

const TONES: Record<LocalAgent['state'], BadgeTone> = {
  missing: 'neutral',
  script: 'neutral',
  unread: 'warning',
  absent: 'neutral',
  elsewhere: 'warning',
  added: 'neutral',
  signed_out: 'warning',
  signed_in: 'success',
}

const CONNECTS = {
  absent: 'panel.agents.connect',
  elsewhere: 'panel.agents.replace',
  added: 'panel.agents.signIn',
  signed_out: 'panel.agents.signIn',
  signed_in: 'panel.agents.signInAgain',
} as const

const connectLabel = (state: LocalAgent['state']) =>
  state === 'missing' || state === 'script' || state === 'unread' ? null : CONNECTS[state]

function Commands({ lines }: { lines: string[] }) {
  return lines.map((line) => (
    <code key={line} className="desktop-panel-command">
      {line}
    </code>
  ))
}

export function LocalAgents({ bridge }: { bridge: Bridge }) {
  const t = usePanelT()
  const found = useReply(bridge.agents)
  const act = useAct()
  const cancelling = useAct()
  const [dialog, confirm] = useConfirm()
  const [waiting, setWaiting] = useState('')
  const title = useRef<HTMLHeadingElement>(null)

  const change = async (agent: LocalAgent, work: () => Promise<void>, approval: boolean) => {
    if (act.busy) return
    setWaiting(approval ? AGENT_NAMES[agent.agent] : '')
    await act.run(work)
    setWaiting('')
    await found.reload()
    title.current?.focus()
  }
  const connect = async (server: string, agent: LocalAgent) => {
    const name = AGENT_NAMES[agent.agent]
    const label = connectLabel(agent.state)
    if (!label) return
    const replacing = agent.state === 'elsewhere'
    const yes = await confirm({
      title: t(replacing ? 'panel.agents.replaceTitle' : 'panel.agents.connectTitle', { name }),
      body: (
        <div className="desktop-panel-notices">
          {replacing && (
            <p className="desktop-panel-text">
              {t.rich('panel.agents.replaceText', { found: <strong key="found">{agent.found}</strong> })}
            </p>
          )}
          <p className="desktop-panel-text">{t('panel.agents.runs', { file: agent.file })}</p>
          <Commands lines={agent.connect} />
          <p className="desktop-panel-text">{t('panel.agents.browser', { server })}</p>
          <p className="desktop-panel-text">{t('panel.agents.model', { name })}</p>
        </div>
      ),
      confirmLabel: t(label),
      tone: replacing ? 'danger' : undefined,
    })
    if (yes) await change(agent, () => bridge.connectAgent(agent.agent, server, agent.mark), true)
  }
  const remove = async (server: string, agent: LocalAgent) => {
    const name = AGENT_NAMES[agent.agent]
    const yes = await confirm({
      title: t('panel.agents.removeTitle', { name }),
      body: (
        <div className="desktop-panel-notices">
          <p className="desktop-panel-text">{t('panel.agents.runs', { file: agent.file })}</p>
          <Commands lines={agent.remove} />
          <p className="desktop-panel-text">{t('panel.agents.removeText')}</p>
        </div>
      ),
      confirmLabel: t('panel.agents.remove'),
      tone: 'danger',
    })
    if (yes) await change(agent, () => bridge.removeAgent(agent.agent, server, agent.mark), false)
  }

  const about = (agent: LocalAgent) => {
    if (agent.state === 'elsewhere') return t('panel.agents.elsewhereAt', { found: agent.found })
    if (agent.state === 'script' || agent.state === 'unread') return t(`panel.agents.help.${agent.state}`)
    return undefined
  }
  const offer = (now: Found) =>
    now.offer !== 'ready' && (
      <Notice
        tone={now.offer === 'no_server' ? 'info' : 'warning'}
        title={t(`panel.agents.offer.${now.offer}.title`)}
        action={
          now.offer === 'unreachable' && (
            <Button size="sm" loading={found.loading} onClick={found.reload}>
              {t('panel.tryAgain')}
            </Button>
          )
        }
      >
        {t(`panel.agents.offer.${now.offer}.text`)}
      </Notice>
    )

  return (
    <Section
      title={t('panel.agents.title')}
      help={t('panel.agents.intro')}
      titleRef={title}
      actions={
        found.data && (
          <Button loading={found.loading} disabled={act.busy} onClick={found.reload}>
            {t('panel.signIns.again')}
          </Button>
        )
      }
    >
      {dialog}
      <Loaded reply={found}>
        {(now) => (
          <>
            {offer(now)}
            <Panel>
              <Rows label={t('panel.agents.title')}>
                {now.agents.map((agent) => {
                  const name = AGENT_NAMES[agent.agent]
                  const label = connectLabel(agent.state)
                  return (
                    <Row
                      key={agent.agent}
                      leading={<AgentMark cli={agent.agent} />}
                      title={name}
                      detail={about(agent)}
                      status={<Badge tone={TONES[agent.state]}>{t(`panel.agents.state.${agent.state}`)}</Badge>}
                      actions={
                        <span className="desktop-panel-actions">
                          {label && now.offer === 'ready' && (
                            <Button
                              size="sm"
                              disabled={act.busy || found.loading}
                              aria-label={t('common.labelFor', { label: t(label), name })}
                              onClick={() => connect(now.server, agent)}
                            >
                              {t(label)}
                            </Button>
                          )}
                          {agent.remove.length > 0 && (
                            <Button
                              size="sm"
                              variant="ghost"
                              disabled={act.busy || found.loading}
                              aria-label={t('common.labelFor', { label: t('panel.agents.remove'), name })}
                              onClick={() => remove(now.server, agent)}
                            >
                              {t('panel.agents.remove')}
                            </Button>
                          )}
                        </span>
                      }
                    />
                  )
                })}
              </Rows>
            </Panel>
          </>
        )}
      </Loaded>
      {act.busy && waiting && (
        <Notice
          title={t('panel.agents.waitingTitle')}
          action={
            <Button size="sm" loading={cancelling.busy} onClick={() => cancelling.run(bridge.cancelAgent)}>
              {t('common.cancel')}
            </Button>
          }
        >
          {t('panel.agents.waitingText', { name: waiting })}
        </Notice>
      )}
      <ActionError error={act.error} />
      <ActionError error={cancelling.error} />
    </Section>
  )
}
