import { lazy, type ReactNode, Suspense, useEffect, useRef, useState } from 'react'
import { type ActivityDisplay, CLI_PRODUCTS } from '../api'
import { appPath } from '../apps/route'
import { has, type Key, type T, useT } from '../i18n'
import { Link, useOpenBeside } from '../router'
import { Details } from '../ui/Details'
import { Icon } from '../ui/Icon'
import { Notice } from '../ui/Notice'
import { ShimmerText } from '../ui/ShimmerText'
import { Skeleton } from '../ui/Skeleton'
import { Spinner } from '../ui/Spinner'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { CliWork } from './CliWork'
import { useDisclosure } from './disclosure'
import { MemoryProposal } from './MemoryProposal'
import { RoutineProposal } from './RoutineProposal'
import { refusedRoutine } from './refusedRoutine'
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

export function ToolRuns({
  tools,
  workspace,
  apps,
  showToolInput = false,
  activity = 'collapsed',
}: {
  tools: ToolUse[]
  workspace: number
  apps: Set<ToolUse>
  showToolInput?: boolean
  activity?: ActivityDisplay
}) {
  const openWhileWorking = activity === 'while_working'
  return toolRuns(shownTools(tools, activity)).map((item) =>
    Array.isArray(item) ? (
      <ToolFold
        key={item[0].id}
        tools={item}
        workspace={workspace}
        apps={apps}
        showToolInput={showToolInput}
        openWhileWorking={openWhileWorking}
      />
    ) : (
      <ToolLine
        key={item.id}
        tool={item}
        workspace={workspace}
        launched={apps.has(item)}
        showToolInput={showToolInput}
        openWhileWorking={openWhileWorking}
      />
    ),
  )
}

function ToolFold({
  tools,
  workspace,
  apps,
  showToolInput,
  openWhileWorking,
}: {
  tools: ToolUse[]
  workspace: number
  apps: Set<ToolUse>
  showToolInput: boolean
  openWhileWorking: boolean
}) {
  const t = useT()
  const running = tools.some((tool) => tool.running)
  const { open, onToggle } = useDisclosure(openWhileWorking && running)
  const count = tools.every((tool) => tool.name === CLI_TOOL)
    ? t('conversations.fold.commands', { count: tools.length })
    : t('conversations.fold.tools', { count: tools.length })
  const failed = tools.filter((tool) => tool.failed && !tool.running).length
  const activity = toolLabel(t, tools[0], showToolInput)
  const sharedActivity = tools.every((tool) => toolLabel(t, tool, showToolInput) === activity)
  return (
    <details className="ui-chat-fold" open={open} onToggle={onToggle}>
      <summary className="ui-chat-fold-summary">
        {running && <Spinner size="sm" />}
        <Details
          items={[
            count,
            sharedActivity && activity,
            failed > 0 && (
              <span className="ui-chat-tool-failed">{t('conversations.fold.failed', { count: failed })}</span>
            ),
          ]}
        />
        <Icon name="chevron-down" size={14} className="ui-chat-fold-chevron" />
      </summary>
      <div className="ui-chat-fold-body">
        {tools.map((tool) => (
          <ToolLine
            key={tool.id}
            tool={tool}
            workspace={workspace}
            launched={apps.has(tool)}
            showToolInput={showToolInput}
            openWhileWorking={openWhileWorking}
          />
        ))}
      </div>
    </details>
  )
}

export function ToolLine({
  tool,
  workspace,
  launched,
  showToolInput = false,
  openWhileWorking = false,
}: {
  tool: ToolUse
  workspace: number
  launched: boolean
  showToolInput?: boolean
  openWhileWorking?: boolean
}) {
  const t = useT()
  const { beside } = useOpenBeside()
  if (tool.name === PRIVATE_STEP) {
    return (
      <div className="ui-chat-tool">
        <p className="ui-chat-tool-line">
          <Icon name="lock" size={14} />
          <span className="ui-chat-tool-label">{t('conversations.tool.private')}</span>
        </p>
      </div>
    )
  }
  const label = toolLabel(t, tool, showToolInput)
  const failed = Boolean(tool.failed) && !tool.running
  const refused = failed ? refusedRoutine(t, tool) : null
  const line = (
    <>
      {tool.running ? (
        <Spinner size="sm" />
      ) : failed ? (
        <Icon name="alert" size={14} className="ui-chat-tool-failed" />
      ) : (
        <Icon name="check" size={14} className="ui-chat-tool-check" />
      )}
      <span className="ui-chat-tool-label">{tool.running ? <ShimmerText>{label}</ShimmerText> : label}</span>
      {failed && <span className="ui-chat-tool-failed">{t('conversations.tool.failed')}</span>}
    </>
  )
  const detailsLabel = t('conversations.tool.detailsFor', { activity: label })
  const callDetails = (
    <ToolOutput label={detailsLabel}>
      {tool.name}
      {showToolInput && tool.input !== undefined ? `\n${JSON.stringify(tool.input, null, 2)}` : ''}
      {failed && showToolInput && tool.reason ? `\n\n${tool.reason}` : ''}
    </ToolOutput>
  )
  const details = (
    <Disclosed label={detailsLabel} title={() => t('conversations.tool.details')}>
      {callDetails}
    </Disclosed>
  )
  return (
    <div className="ui-chat-tool">
      {tool.output ? (
        <CliOutput
          opensByItself={openWhileWorking && Boolean(tool.running)}
          output={tool.output}
          line={line}
          label={label}
          workspace={workspace}
        >
          {callDetails}
        </CliOutput>
      ) : (
        <p className="ui-chat-tool-line">
          {line}
          {tool.app && !launched && (
            <Link
              className="ui-chat-tool-link"
              href={appPath(workspace, tool.app.space, tool.app.app)}
              onClick={(e) => {
                if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || !tool.app) return
                e.preventDefault()
                beside(appPath(workspace, tool.app.space, tool.app.app))
              }}
            >
              {t('conversations.openApp')}
            </Link>
          )}
        </p>
      )}
      {!tool.output && details}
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

function Disclosed({
  label,
  title,
  children,
}: {
  label?: string
  title: (open: boolean) => string
  children: ReactNode
}) {
  const { open, onToggle } = useDisclosure(false)
  return (
    <details className="ui-chat-tool-output" open={open} onToggle={onToggle}>
      <summary className="ui-chat-tool-line" aria-label={label}>
        {title(open)}
        <Icon name="chevron-down" size={14} className="ui-chat-tool-chevron" />
      </summary>
      {open && children}
    </details>
  )
}

function CliOutput({
  opensByItself,
  output,
  line,
  label,
  workspace,
  children,
}: {
  opensByItself: boolean
  output: string
  line: ReactNode
  label: string
  workspace: number
  children: ReactNode
}) {
  const t = useT()
  const { open, onToggle, keep } = useDisclosure(opensByItself)
  return (
    <details className="ui-chat-tool-output" open={open} onToggle={onToggle}>
      <summary className="ui-chat-tool-line">
        {line}
        <Icon name="chevron-down" size={14} className="ui-chat-tool-chevron" />
      </summary>
      {open && (
        <section
          className="ui-chat-work"
          aria-label={t('conversations.steps.label', { activity: label })}
          onPointerDown={keep}
          onWheel={keep}
          onKeyDown={keep}
        >
          <CliWork output={output} workspace={workspace} />
          <Disclosed title={(shown) => t(shown ? 'conversations.steps.hideRaw' : 'conversations.steps.showRaw')}>
            <ToolOutput label={t('conversations.tool.outputFor', { activity: label })}>{output}</ToolOutput>
            {children}
          </Disclosed>
        </section>
      )}
    </details>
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

function toolLabel(t: T, tool: ToolUse, showToolInput: boolean): string {
  if (tool.name === HELP_TOOL) return t('conversations.tool.help')
  if (tool.name !== CLI_TOOL) {
    const key = `conversations.tool.labels.${tool.name}`
    if (!has(key)) return t('conversations.tool.unknown')
    const args =
      showToolInput && tool.input && typeof tool.input === 'object' && !Array.isArray(tool.input)
        ? (tool.input as Record<string, unknown>)
        : undefined
    if (tool.name === 'search_docs' && typeof args?.query === 'string' && args.query.trim())
      return t('conversations.tool.searchQuery', { query: args.query })
    const action = t(key as Key)
    if (
      ['read_doc', 'write_doc', 'delete_doc', 'restore_doc', 'doc_history'].includes(tool.name) &&
      typeof args?.path === 'string' &&
      args.path.trim()
    )
      return t('conversations.tool.filePath', { action, path: args.path })
    return action
  }
  if (!tool.cli) return tool.running ? t('conversations.tool.someCliWorking') : t('conversations.tool.someCliWorked')
  const cli = CLI_PRODUCTS[tool.cli]
  return tool.running ? t('conversations.tool.cliWorking', { cli }) : t('conversations.tool.cliWorked', { cli })
}
