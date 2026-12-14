import { lazy, type ReactNode, Suspense, useEffect, useRef, useState } from 'react'
import { CLI_PRODUCTS } from '../api'
import { appPath } from '../apps/route'
import { has, type Key, type T, useT } from '../i18n'
import { Link, useOpenBeside } from '../router'
import { Details } from '../ui/Details'
import { Icon } from '../ui/Icon'
import { Skeleton } from '../ui/Skeleton'
import { Spinner } from '../ui/Spinner'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { RoutineProposal } from './RoutineProposal'
import { APP_TOOLS, type AppRef, CLI_TOOL, HELP_TOOL, ROUTINE_TOOLS, type ToolUse } from './transcript'

const AppPreview = lazy(() => {
  void import('../apps/AppView').catch(() => {})
  return import('../apps/AppPreview').then((m) => ({ default: m.AppPreview }))
})

const stays = (tool: ToolUse) =>
  Boolean(tool.app || tool.routine || tool.help) ||
  tool.name === HELP_TOOL ||
  APP_TOOLS.has(tool.name) ||
  ROUTINE_TOOLS.has(tool.name)

export function toolRuns(tools: ToolUse[]): (ToolUse | ToolUse[])[] {
  const out: (ToolUse | ToolUse[])[] = []
  let run: ToolUse[] = []
  const close = () => {
    if (run.length === 1) out.push(run[0])
    else if (run.length > 1) out.push(run)
    run = []
  }
  for (const tool of tools) {
    if (stays(tool)) {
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
}: {
  tools: ToolUse[]
  workspace: number
  apps: Set<ToolUse>
  showToolInput?: boolean
}) {
  return toolRuns(tools).map((item) =>
    Array.isArray(item) ? (
      <ToolFold key={item[0].id} tools={item} workspace={workspace} apps={apps} showToolInput={showToolInput} />
    ) : (
      <ToolLine
        key={item.id}
        tool={item}
        workspace={workspace}
        launched={apps.has(item)}
        showToolInput={showToolInput}
      />
    ),
  )
}

function ToolFold({
  tools,
  workspace,
  apps,
  showToolInput,
}: {
  tools: ToolUse[]
  workspace: number
  apps: Set<ToolUse>
  showToolInput: boolean
}) {
  const t = useT()
  const running = tools.some((tool) => tool.running)
  const [open, setOpen] = useState(running)
  const touched = useRef(false)
  useEffect(() => {
    if (!touched.current) setOpen(running)
  }, [running])
  const count = tools.every((tool) => tool.name === CLI_TOOL)
    ? t('conversations.fold.commands', { count: tools.length })
    : t('conversations.fold.tools', { count: tools.length })
  const failed = tools.filter((tool) => tool.failed && !tool.running).length
  const activity = toolLabel(t, tools[0], showToolInput)
  const sharedActivity = tools.every((tool) => toolLabel(t, tool, showToolInput) === activity)
  return (
    <details
      className="ui-chat-fold"
      open={open}
      onToggle={(e) => {
        const now = e.currentTarget.open
        if (now !== open) {
          touched.current = true
          setOpen(now)
        }
      }}
    >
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
}: {
  tool: ToolUse
  workspace: number
  launched: boolean
  showToolInput?: boolean
}) {
  const t = useT()
  const { beside } = useOpenBeside()
  const [detailsOpen, setDetailsOpen] = useState(false)
  const label = toolLabel(t, tool, showToolInput)
  const failed = Boolean(tool.failed) && !tool.running
  const line = (
    <>
      {tool.running ? (
        <Spinner size="sm" />
      ) : failed ? (
        <Icon name="alert" size={14} className="ui-chat-tool-failed" />
      ) : (
        <Icon name="check" size={14} className="ui-chat-tool-check" />
      )}
      <span className="ui-chat-tool-label">{label}</span>
      {failed && <span className="ui-chat-tool-failed">{t('conversations.tool.failed')}</span>}
    </>
  )
  return (
    <div className="ui-chat-tool">
      {tool.output ? (
        <CliOutput running={Boolean(tool.running)} output={tool.output} line={line} label={label} />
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
      <details className="ui-chat-tool-output" onToggle={(event) => setDetailsOpen(event.currentTarget.open)}>
        <summary className="ui-chat-tool-line" aria-label={t('conversations.tool.detailsFor', { activity: label })}>
          {t('conversations.tool.details')}
          <Icon name="chevron-down" size={14} className="ui-chat-tool-chevron" />
        </summary>
        {detailsOpen && (
          <ToolOutput label={t('conversations.tool.detailsFor', { activity: label })}>
            {tool.name}
            {showToolInput && tool.input !== undefined ? `\n${JSON.stringify(tool.input, null, 2)}` : ''}
            {failed && showToolInput && tool.reason ? `\n\n${tool.reason}` : ''}
          </ToolOutput>
        )}
      </details>
      {tool.app && launched && <InlineApp workspace={workspace} app={tool.app} />}
      {tool.routine && <RoutineProposal workspace={workspace} routine={tool.routine.id} />}
    </div>
  )
}

function CliOutput({
  running,
  output,
  line,
  label,
}: {
  running: boolean
  output: string
  line: ReactNode
  label: string
}) {
  const t = useT()
  const [open, setOpen] = useState(running)
  const touched = useRef(false)
  useEffect(() => {
    if (!touched.current) setOpen(running)
  }, [running])
  return (
    <details
      className="ui-chat-tool-output"
      open={open}
      onToggle={(e) => {
        const now = e.currentTarget.open
        if (now !== open) {
          touched.current = true
          setOpen(now)
        }
      }}
    >
      <summary className="ui-chat-tool-line">
        {line}
        <Icon name="chevron-down" size={14} className="ui-chat-tool-chevron" />
      </summary>
      <ToolOutput
        label={t('conversations.tool.outputFor', { activity: label })}
        open={open}
        onInteract={() => {
          touched.current = true
        }}
      >
        {output}
      </ToolOutput>
    </details>
  )
}

function ToolOutput({
  label,
  open = true,
  onInteract,
  children,
}: {
  label: string
  open?: boolean
  onInteract?: () => void
  children: ReactNode
}) {
  const box = useRef<HTMLElement>(null)
  const [scrollable, setScrollable] = useState(false)
  useEffect(() => {
    const el = box.current
    if (!open || !el || typeof ResizeObserver === 'undefined') return
    // Streaming can grow the text even while the scroll box stays capped.
    const observer = new ResizeObserver(() => setScrollable(el.scrollHeight > el.clientHeight))
    observer.observe(el)
    if (el.firstElementChild) observer.observe(el.firstElementChild)
    return () => observer.disconnect()
  }, [open])
  return (
    <section
      ref={box}
      className="ui-chat-output"
      dir="ltr"
      aria-label={label}
      tabIndex={scrollable ? 0 : undefined}
      onScroll={onInteract}
      onPointerDown={onInteract}
    >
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
