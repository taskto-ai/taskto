import { lazy, type ReactNode, Suspense, useEffect, useRef, useState } from 'react'
import { CLI_PRODUCTS } from '../api'
import { appPath } from '../apps/route'
import { type T, useT } from '../i18n'
import { Link, useOpenBeside } from '../router'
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

export function ToolRuns({ tools, workspace, apps }: { tools: ToolUse[]; workspace: number; apps: Set<ToolUse> }) {
  return toolRuns(tools).map((item) =>
    Array.isArray(item) ? (
      <ToolFold key={item[0].id} tools={item} workspace={workspace} apps={apps} />
    ) : (
      <ToolLine key={item.id} tool={item} workspace={workspace} launched={apps.has(item)} />
    ),
  )
}

function ToolFold({ tools, workspace, apps }: { tools: ToolUse[]; workspace: number; apps: Set<ToolUse> }) {
  const t = useT()
  const running = tools.some((tool) => tool.running)
  const [open, setOpen] = useState(running)
  const touched = useRef(false)
  useEffect(() => {
    if (!touched.current) setOpen(running)
  }, [running])
  const label = tools.every((tool) => tool.name === CLI_TOOL)
    ? t('conversations.fold.commands', { count: tools.length })
    : t('conversations.fold.tools', { count: tools.length })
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
        <span>{label}</span>
        <Icon name="chevron-down" size={14} className="ui-chat-fold-chevron" />
      </summary>
      <div className="ui-chat-fold-body">
        {tools.map((tool) => (
          <ToolLine key={tool.id} tool={tool} workspace={workspace} launched={apps.has(tool)} />
        ))}
      </div>
    </details>
  )
}

export function ToolLine({ tool, workspace, launched }: { tool: ToolUse; workspace: number; launched: boolean }) {
  const t = useT()
  const { beside } = useOpenBeside()
  const line = (
    <>
      {tool.running ? <Spinner size="sm" /> : <Icon name="check" size={14} className="ui-chat-tool-check" />}
      <span className="ui-chat-tool-label">{toolLabel(t, tool)}</span>
    </>
  )
  return (
    <div className="ui-chat-tool">
      {tool.output ? (
        <CliOutput running={Boolean(tool.running)} output={tool.output} line={line} />
      ) : (
        <p className="ui-chat-tool-line">
          {line}
          {tool.app && !launched && (
            <>
              <span aria-hidden="true">{'·'}</span>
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
            </>
          )}
        </p>
      )}
      {tool.app && launched && <InlineApp workspace={workspace} app={tool.app} />}
      {tool.routine && <RoutineProposal workspace={workspace} routine={tool.routine.id} />}
    </div>
  )
}

function CliOutput({ running, output, line }: { running: boolean; output: string; line: ReactNode }) {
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
      <pre
        className="ui-chat-output"
        onScroll={() => {
          touched.current = true
        }}
        onPointerDown={() => {
          touched.current = true
        }}
      >
        {output}
      </pre>
    </details>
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

function toolLabel(t: T, tool: ToolUse): ReactNode {
  if (tool.name === HELP_TOOL) return t('conversations.tool.help')
  if (tool.name !== CLI_TOOL)
    return t.rich('conversations.tool.used', {
      name: (
        <code key="name" className="ui-chat-tool-name">
          {tool.name}
        </code>
      ),
    })
  if (!tool.cli) return tool.running ? t('conversations.tool.someCliWorking') : t('conversations.tool.someCliWorked')
  const cli = CLI_PRODUCTS[tool.cli]
  return tool.running ? t('conversations.tool.cliWorking', { cli }) : t('conversations.tool.cliWorked', { cli })
}
