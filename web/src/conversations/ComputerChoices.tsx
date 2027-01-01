import { type ReactNode, useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import {
  type AgentComputer,
  api,
  type ComputerAgent,
  type ComputerAgents,
  cliAccountTitle,
  cliOfProvider,
  type ModelRef,
} from '../api'
import { useComputers } from '../browser/computers'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { inDesktopApp } from '../settings/desktopApp'
import { useComputersHere } from '../settings/hereComputer'
import { MenuItem, MenuSection } from '../ui/Menu'
import { AgentMark } from '../ui/providerMarks/ProviderMark'
import { ComputerStep, computerAgentsPath, type PickedAccount, type Step } from './ComputerStep'
import { ToolbarMark } from './ToolbarMark'

const WAITING_POLL_MS = 5000
const COMPUTER = <ToolbarMark name="computer" size={20} />

export function useComputerChoice({
  workspace,
  enabled,
  current,
  onPick,
  detail,
}: {
  workspace: number
  enabled: boolean
  current?: ModelRef
  onPick: (model: ModelRef, title: string) => void
  detail?: (selection: string) => ReactNode
}) {
  const on = useComputers() && enabled
  const [step, setStep] = useState<Step | null>(null)
  const [reopen, setReopen] = useState(0)
  const pick = (a: PickedAccount) => {
    setStep(null)
    onPick(
      {
        provider: `cli-${a.cli}`,
        model_id: current && cliOfProvider(current.provider) === a.cli ? current.model_id : a.model,
        account: a.selection,
      },
      cliAccountTitle(a),
    )
  }
  const goBack = () => {
    setStep(null)
    setReopen((n) => n + 1)
  }
  return {
    on,
    reopen,
    items: on ? (
      <ComputerItems workspace={workspace} selected={current?.account} detail={detail} onStep={setStep} onPick={pick} />
    ) : null,
    dialog:
      step &&
      createPortal(
        <ComputerStep
          workspace={workspace}
          step={step}
          onClose={() => setStep(null)}
          onReturn={goBack}
          onPick={pick}
        />,
        document.body,
      ),
  }
}

function ComputerItems({
  workspace,
  selected,
  detail,
  onStep,
  onPick,
}: {
  workspace: number
  selected?: string
  detail?: (selection: string) => ReactNode
  onStep: (s: Step) => void
  onPick: (a: PickedAccount) => void
}) {
  const t = useT()
  const inApp = inDesktopApp()
  const list = useLoad(() => api<ComputerAgents>(computerAgentsPath(workspace)), [workspace])
  const { here, computers, nameOf } = useComputersHere(list.data?.computers ?? [])
  const reload = list.reload
  const held = list.data?.computers.some((c) => c.state !== 'ready') === true
  useEffect(() => {
    if (!held) return
    const timer = window.setInterval(() => {
      if (!document.hidden) reload()
    }, WAITING_POLL_MS)
    return () => window.clearInterval(timer)
  }, [held, reload])

  if (!list.data) {
    return (
      <MenuSection mark={COMPUTER} label={t('conversations.computers.menu')}>
        <p className="ui-chat-model-help" role="status">
          {t(list.error ? 'conversations.computers.readFailed' : 'conversations.computers.reading')}
        </p>
      </MenuSection>
    )
  }
  const { blocked } = list.data
  if (blocked) {
    if (!inApp) return null
    return (
      <MenuSection mark={COMPUTER} label={t('conversations.computers.menu')}>
        <p className="ui-chat-model-help">{t(`conversations.computers.blocked.${blocked}`)}</p>
      </MenuSection>
    )
  }
  return (
    <>
      {computers.map((c) => (
        <ComputerGroup
          key={c.id}
          computer={c}
          here={c.id === here}
          label={nameOf(c)}
          selected={selected}
          detail={detail}
          onStep={onStep}
          onPick={onPick}
        />
      ))}
      {inApp && here === null && (
        <MenuSection mark={COMPUTER} label={t('conversations.computers.menu')}>
          <MenuItem
            icon="plus"
            description={t(
              computers.length > 0 ? 'conversations.computers.connectMore' : 'conversations.computers.connectHelp',
            )}
            onSelect={() => onStep({ kind: 'pair' })}
          >
            {t('conversations.computers.connect')}
          </MenuItem>
        </MenuSection>
      )}
    </>
  )
}

function ComputerGroup({
  computer: c,
  here,
  label,
  selected,
  detail,
  onStep,
  onPick,
}: {
  computer: AgentComputer
  here: boolean
  label: string
  selected?: string
  detail?: (selection: string) => ReactNode
  onStep: (s: Step) => void
  onPick: (a: PickedAccount) => void
}) {
  const t = useT()
  if (c.state !== 'ready') {
    const state = c.state
    return (
      <MenuSection mark={COMPUTER} label={label}>
        <MenuItem
          description={t(`conversations.computers.stateHelp.${state}`)}
          onSelect={() => onStep({ kind: 'computer', computer: { ...c, state }, here })}
        >
          {t(`conversations.computers.state.${state}`)}
        </MenuItem>
      </MenuSection>
    )
  }
  return (
    <MenuSection mark={COMPUTER} label={label}>
      {c.restricted && <p className="ui-chat-model-help">{t('conversations.computers.restricted')}</p>}
      {c.agents.map((a) => (
        <AgentItem
          key={`${a.cli}-${a.slot}`}
          agent={a}
          selected={selected}
          detail={detail}
          onSelect={() =>
            a.state === 'connected' && a.selection ? onPick(a) : onStep({ kind: 'agent', computer: c, agent: a })
          }
        />
      ))}
    </MenuSection>
  )
}

function AgentItem({
  agent: a,
  selected,
  detail,
  onSelect,
}: {
  agent: ComputerAgent
  selected?: string
  detail?: (selection: string) => ReactNode
  onSelect: () => void
}) {
  const t = useT()
  const connected = a.state === 'connected' && a.selection !== ''
  return (
    <MenuItem
      mark={<AgentMark cli={a.cli} />}
      checked={connected ? selected === a.selection : undefined}
      disabled={a.state === 'not_allowed' || a.state === 'no_room'}
      onSelect={onSelect}
    >
      <span className="ui-chat-model-item">
        <span>{cliAccountTitle(a)}</span>
        <span className="ui-chat-model-meta">{t(`conversations.computers.agent.${a.state}`)}</span>
        {connected && detail?.(a.selection)}
      </span>
    </MenuItem>
  )
}
