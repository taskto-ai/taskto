import { lazy, type ReactNode, Suspense, useEffect, useId, useRef, useState } from 'react'
import type { ActivityDisplay } from '../api'
import { appPath } from '../apps/route'
import { useT } from '../i18n'
import { Link, useOpenBeside } from '../router'
import { Details } from '../ui/Details'
import { Disclosure, DisclosureButton, useDisclosure } from '../ui/Disclosure'
import { Icon } from '../ui/Icon'
import { Notice } from '../ui/Notice'
import { AgentMark } from '../ui/providerMarks/ProviderMark'
import { Skeleton } from '../ui/Skeleton'
import { Spinner } from '../ui/Spinner'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { CliWork } from './CliWork'
import { MemoryProposal } from './MemoryProposal'
import { RoutineProposal } from './RoutineProposal'
import { refusedRoutine } from './refusedRoutine'
import { StepLabel } from './StepLabel'
import { type StepState, stepIcon, stepSentence, stepState, stepText } from './stepText'
import {
  APP_TOOLS,
  type AppRef,
  CLI_TOOL,
  HELP_TOOL,
  MEMORY_TOOL,
  PRIVATE_STEP,
  ROUTINE_TOOLS,
  type ToolUse,
} from './transcript'

const AppPreview = lazy(() => {
  void import('../apps/AppView').catch(() => {})
  return import('../apps/AppPreview').then((m) => ({ default: m.AppPreview }))
})

const stays = (tool: ToolUse) =>
  Boolean(tool.app || tool.routine || tool.help) ||
  tool.name === HELP_TOOL ||
  tool.name === MEMORY_TOOL ||
  APP_TOOLS.has(tool.name) ||
  ROUTINE_TOOLS.has(tool.name)

export const shownTools = (tools: ToolUse[], activity: ActivityDisplay) =>
  activity === 'hidden' ? tools.filter((tool) => stays(tool) || (tool.failed && !tool.running)) : tools

export function toolRuns(tools: ToolUse[]): (ToolUse | ToolUse[])[] {
  const out: (ToolUse | ToolUse[])[] = []
  let run: ToolUse[] = []
  const close = () => {
    if (run.length === 1) out.push(run[0])
    else if (run.length > 1) out.push(run)
    run = []
  }
  for (const tool of tools) {
    if (stays(tool) || tool.name === PRIVATE_STEP) {
      close()
      out.push(tool)
    } else run.push(tool)
  }
  close()
  return out
}

const NONE: ReadonlySet<string> = new Set()

function keyed(tools: ToolUse[]): { key: string; tool: ToolUse }[] {
  const seen = new Map<string, number>()
  return tools.map((tool) => {
    const again = seen.get(tool.id) ?? 0
    seen.set(tool.id, again + 1)
    return { key: again ? `${tool.id}~${again}` : tool.id, tool }
  })
}

type Shown = {
  workspace: number
  apps: Set<ToolUse>
  showToolInput?: boolean
  waiting?: ReadonlySet<string>
}

export function ToolRuns({
  tools,
  live,
  activity = 'collapsed',
  ...shown
}: Shown & {
  tools: ToolUse[]
  live?: boolean
  activity?: ActivityDisplay
}) {
  const openWhileWorking = activity === 'while_working'
  const shownNow = shownTools(tools, activity)
  const keys = new Map(keyed(shownNow).map(({ key, tool }) => [tool, key]))
  const items = toolRuns(shownNow)
  return items.map((item, i) => {
    const first = Array.isArray(item) ? item[0] : item
    const key = keys.get(first)
    if (!Array.isArray(item) && (stays(item) || item.name === PRIVATE_STEP))
      return <ToolLine key={key} tool={item} {...lineProps(item, shown)} openWhileWorking={openWhileWorking} />
    return (
      <StepGroup
        key={key}
        tools={Array.isArray(item) ? item : [item]}
        live={Boolean(live) && i === items.length - 1}
        openWhileWorking={openWhileWorking}
        {...shown}
      />
    )
  })
}

const lineProps = (tool: ToolUse, { workspace, apps, showToolInput, waiting = NONE }: Shown) => ({
  workspace,
  launched: apps.has(tool),
  showToolInput,
  waiting: waiting.has(tool.key),
})

function StepGroup({
  tools,
  live,
  openWhileWorking,
  ...shown
}: Shown & {
  tools: ToolUse[]
  live: boolean
  openWhileWorking: boolean
}) {
  const { showToolInput = false, waiting = NONE } = shown
  const list = useId()
  const running = tools.filter((tool) => tool.running)
  const { open, toggle, show } = useDisclosure(openWhileWorking && (live || running.length > 0))
  const asking = running.find((tool) => waiting.has(tool.key))
  const now = asking ?? running.at(-1)
  const asks = Boolean(asking)
  const many = tools.length > 1
  const lines = keyed(tools).filter(({ tool }) => !many || open || isFailed(tool))
  return (
    <div className="ui-chat-steps-group">
      {many && (
        <div className="ui-chat-steps-head">
          <DisclosureButton
            open={open}
            onToggle={toggle}
            controls={lines.length > 0 ? list : undefined}
            icon={<GroupMark now={now} waiting={asks} />}
            end={(now || tools.some(isFailed)) && <GroupState tools={tools} now={now} waiting={asks} />}
          >
            <GroupLabel tools={tools} now={now} waiting={asks} showToolInput={showToolInput} />
          </DisclosureButton>
        </div>
      )}
      {lines.length > 0 && (
        <div id={list} className="ui-chat-steps-lines" data-nested={many || undefined}>
          {lines.map(({ key, tool }) => (
            <ToolLine
              key={key}
              tool={tool}
              {...lineProps(tool, shown)}
              openWhileWorking={openWhileWorking}
              onOpened={show}
            />
          ))}
        </div>
      )}
    </div>
  )
}

const isFailed = (tool: ToolUse) => Boolean(tool.failed) && !tool.running

function GroupMark({ now, waiting }: { now?: ToolUse; waiting: boolean }) {
  return now ? <StepMark state={waiting ? 'waiting' : 'running'} tool={now} /> : <Icon name="agent" size={16} />
}

function GroupLabel({
  tools,
  now,
  waiting,
  showToolInput,
}: {
  tools: ToolUse[]
  now?: ToolUse
  waiting: boolean
  showToolInput: boolean
}) {
  const t = useT()
  if (now) return <StepLabel text={stepText(t, now, showToolInput, waiting)} moving={!waiting} />
  const action = tools.every((tool) => tool.name === CLI_TOOL)
    ? t('conversations.fold.commands', { count: tools.length })
    : t('conversations.fold.tools', { count: tools.length })
  const [first, ...others] = tools.map((tool) => stepSentence(t, tool, showToolInput))
  return <StepLabel text={others.every((other) => other === first) ? { action, target: first } : { action }} />
}

function GroupState({ tools, now, waiting }: { tools: ToolUse[]; now?: ToolUse; waiting: boolean }) {
  const t = useT()
  const failed = tools.filter(isFailed).length
  return (
    <Details
      className="ui-chat-steps-facts"
      items={[
        failed > 0 && (
          <span className="ui-chat-tool-state" data-state="failed">
            {t('conversations.fold.failed', { count: failed })}
          </span>
        ),
        waiting && <StateWord state="waiting" />,
        now && t('conversations.fold.steps', { count: tools.length }),
      ]}
    />
  )
}

const MARKS = { failed: 'alert', refused: 'block', waiting: 'clock' } as const

function StepMark({ state, tool }: { state: StepState; tool: ToolUse }) {
  if (state === 'running') return <Spinner size="sm" />
  if (state === 'done')
    return tool.cli ? <AgentMark cli={tool.cli} size={16} /> : <Icon name={stepIcon(tool.name)} size={16} />
  return (
    <span className="ui-chat-tool-mark" data-state={state}>
      <Icon name={MARKS[state]} size={16} />
    </span>
  )
}

const WORDS = {
  running: 'conversations.tool.running',
  waiting: 'conversations.tool.waiting',
  failed: 'conversations.tool.failed',
  refused: 'conversations.tool.refused',
} as const

function StateWord({ state }: { state: Exclude<StepState, 'done'> }) {
  const t = useT()
  return (
    <span className="ui-chat-tool-state" data-state={state}>
      {t(WORDS[state])}
    </span>
  )
}

export function ToolLine({
  tool,
  workspace,
  launched,
  showToolInput = false,
  openWhileWorking = false,
  waiting = false,
  onOpened,
}: {
  tool: ToolUse
  workspace: number
  launched: boolean
  showToolInput?: boolean
  openWhileWorking?: boolean
  waiting?: boolean
  onOpened?: () => void
}) {
  const t = useT()
  const disclosure = useDisclosure(openWhileWorking && Boolean(tool.running) && Boolean(tool.output))
  if (tool.name === PRIVATE_STEP) {
    return (
      <div className="ui-chat-tool">
        <p className="ui-chat-tool-line">
          <Icon name="lock" size={16} className="ui-chat-tool-lock" />
          <span>{t('conversations.tool.private')}</span>
        </p>
      </div>
    )
  }
  const state = stepState(tool, showToolInput, waiting)
  const refused = tool.failed && !tool.running ? refusedRoutine(t, tool) : null
  const saysItself = state === 'running' && tool.name === CLI_TOOL
  const toggle = () => {
    if (!disclosure.open) onOpened?.()
    disclosure.toggle()
  }
  return (
    <div className="ui-chat-tool" data-state={state}>
      <Disclosure
        state={{ open: disclosure.open, toggle }}
        icon={<StepMark state={state} tool={tool} />}
        summary={<StepLabel text={stepText(t, tool, showToolInput, waiting)} moving={state === 'running'} />}
        end={state !== 'done' && !saysItself && <StateWord state={state} />}
        action={tool.app && !launched && <AppLink workspace={workspace} app={tool.app} />}
      >
        <StepDetails tool={tool} workspace={workspace} showToolInput={showToolInput} keep={disclosure.keep} />
      </Disclosure>
      {refused && (
        <Notice tone="warning" live={false}>
          {refused}
        </Notice>
      )}
      {tool.app && launched && <InlineApp workspace={workspace} app={tool.app} />}
      {tool.memory && <MemoryProposal workspace={workspace} proposal={tool.memory.id} />}
      {tool.routine && <RoutineProposal workspace={workspace} routine={tool.routine.id} />}
    </div>
  )
}

function AppLink({ workspace, app }: { workspace: number; app: AppRef }) {
  const t = useT()
  const { beside } = useOpenBeside()
  const path = appPath(workspace, app.space, app.app)
  return (
    <Link
      className="ui-chat-tool-link"
      href={path}
      onClick={(e) => {
        if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
        e.preventDefault()
        beside(path)
      }}
    >
      {t('conversations.openApp')}
    </Link>
  )
}

function callText(tool: ToolUse, showToolInput: boolean): string {
  if (!showToolInput) return tool.name
  const input = tool.input === undefined ? '' : `\n${JSON.stringify(tool.input, null, 2)}`
  return `${tool.name}${input}${isFailed(tool) && tool.reason ? `\n\n${tool.reason}` : ''}`
}

function StepDetails({
  tool,
  workspace,
  showToolInput,
  keep,
}: {
  tool: ToolUse
  workspace: number
  showToolInput: boolean
  keep: () => void
}) {
  const t = useT()
  const activity = stepSentence(t, tool, showToolInput)
  const call = (
    <ToolOutput label={t('conversations.tool.detailsFor', { activity })}>{callText(tool, showToolInput)}</ToolOutput>
  )
  if (!tool.output) return call
  return (
    <section
      className="ui-chat-work"
      aria-label={t('conversations.steps.label', { activity })}
      onPointerDown={keep}
      onWheel={keep}
      onKeyDown={keep}
    >
      <CliWork output={tool.output} workspace={workspace} />
      <RawOutput label={t('conversations.tool.outputFor', { activity })} output={tool.output}>
        {call}
      </RawOutput>
    </section>
  )
}

function RawOutput({ label, output, children }: { label: string; output: string; children: ReactNode }) {
  const t = useT()
  const state = useDisclosure()
  return (
    <Disclosure
      look="text"
      state={state}
      summary={t(state.open ? 'conversations.steps.hideRaw' : 'conversations.steps.showRaw')}
    >
      <ToolOutput label={label}>{output}</ToolOutput>
      {children}
    </Disclosure>
  )
}

function ToolOutput({ label, children }: { label: string; children: ReactNode }) {
  const box = useRef<HTMLElement>(null)
  const [scrollable, setScrollable] = useState(false)
  useEffect(() => {
    const el = box.current
    if (!el || typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(() => setScrollable(el.scrollHeight > el.clientHeight))
    observer.observe(el)
    if (el.firstElementChild) observer.observe(el.firstElementChild)
    return () => observer.disconnect()
  }, [])
  return (
    <section ref={box} className="ui-chat-output" dir="ltr" aria-label={label} tabIndex={scrollable ? 0 : undefined}>
      <pre>{children}</pre>
    </section>
  )
}

function InlineApp({ workspace, app }: { workspace: number; app: AppRef }) {
  const t = useT()
  return (
    <Suspense
      fallback={
        <div className="ui-chat-app-loading" aria-busy="true">
          <VisuallyHidden>{t('app.loading')}</VisuallyHidden>
          <Skeleton shape="block" height="8rem" />
        </div>
      }
    >
      <AppPreview workspace={workspace} space={app.space} app={app.app} />
    </Suspense>
  )
}
