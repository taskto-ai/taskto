import { memo, useMemo } from 'react'
import { has, type Key, useT } from '../i18n'
import { type LinkHandler, Markdown } from '../markdown'
import { inAppPath, useOpenBeside } from '../router'
import { Details } from '../ui/Details'
import { Icon, type IconName } from '../ui/Icon'
import { type CliAsk, type CliCallView, type CliStep, cliSteps, describeCall } from './cliSteps'

const LONG = 100

const ICONS: Record<string, IconName> = {
  read: 'file',
  write: 'edit',
  edit: 'edit',
  multiedit: 'edit',
  notebookedit: 'edit',
  file_change: 'edit',
  grep: 'search',
  glob: 'search',
  websearch: 'search',
  web_search: 'search',
  webfetch: 'browser',
  bash: 'terminal',
  shell: 'terminal',
}

const iconOf = ({ name, tasktoTool }: CliCallView): IconName =>
  !name ? 'terminal' : tasktoTool ? 'apps' : (ICONS[name.toLowerCase()] ?? 'settings')

export function CliWork({ output, workspace }: { output: string; workspace: number }) {
  const steps = useMemo(() => cliSteps(output), [output])
  return (
    <ol className="ui-chat-steps">
      {steps.map((step) => (
        <li key={step.line} className="ui-chat-step" data-kind={step.kind}>
          <Step step={step} workspace={workspace} />
        </li>
      ))}
    </ol>
  )
}

function Step({ step, workspace }: { step: CliStep; workspace: number }) {
  switch (step.kind) {
    case 'narration':
      return <Narration text={step.text} workspace={workspace} />
    case 'call':
      return <Call text={step.text} ask={step.ask} />
    case 'problem':
      return <Problem text={step.text} />
    case 'notice':
      return (
        <div className="ui-chat-step-line">
          <Icon name="info" size={14} className="ui-chat-step-icon" />
          <p className="ui-chat-step-text" dir="auto">
            {step.text}
          </p>
        </div>
      )
    case 'plain':
      return (
        <p className="ui-chat-step-text" dir="auto">
          {step.text}
        </p>
      )
  }
}

const Narration = memo(function Narration({ text, workspace }: { text: string; workspace: number }) {
  const { beside } = useOpenBeside()
  const onLink: LinkHandler = (href) => {
    const path = inAppPath(href, workspace)
    return path === null ? null : () => beside(path)
  }
  return (
    <div className="ui-chat-step-prose" dir="auto">
      <Markdown text={text} headingShift={2} onLink={onLink} />
    </div>
  )
})

function Call({ text, ask }: { text: string; ask?: CliAsk }) {
  const t = useT()
  const view = describeCall(text)
  const key = `conversations.tool.labels.${view.tasktoTool}`
  const known = view.tasktoTool !== undefined && has(key)
  const name = known ? t(key as Key) : view.name
  const folds = view.partial || known || view.detail.includes('\n') || view.detail.length > LONG
  const full = [view.detail, (view.partial || known) && text].filter(Boolean).join('\n\n')
  return (
    <>
      <Line icon={iconOf(view)} name={name} shellName={!known} detail={view.detail} full={folds ? full : undefined} />
      {ask && (
        <p className="ui-chat-step-note">
          <Details
            items={[
              t('conversations.steps.asked'),
              ask.answer &&
                t(ask.answer.allowed ? 'conversations.steps.saysAllowed' : 'conversations.steps.saysDenied'),
              ask.answer?.reason && <bdi>{t('conversations.steps.reason', { reason: ask.answer.reason })}</bdi>,
            ]}
          />
        </p>
      )}
    </>
  )
}

function Problem({ text }: { text: string }) {
  const t = useT()
  const folds = text.includes('\n') || text.length > LONG
  return (
    <>
      <Line icon="info" name="" detail={text} full={folds ? text : undefined} />
      <p className="ui-chat-step-note">{t('conversations.steps.problem')}</p>
    </>
  )
}

function Line({
  icon,
  name,
  shellName = false,
  detail,
  full,
}: {
  icon: IconName
  name: string
  shellName?: boolean
  detail: string
  full?: string
}) {
  const quiet = shellName && icon === 'terminal' && !detail.startsWith('{')
  const line = (
    <>
      <Icon name={icon} size={14} className="ui-chat-step-icon" />
      {name && !quiet && <span className="ui-chat-step-name">{name}</span>}
      {detail && (
        <code className="ui-chat-step-detail" dir="ltr">
          {full === undefined ? detail : detail.split('\n', 1)[0]}
        </code>
      )}
    </>
  )
  if (full === undefined) return <div className="ui-chat-step-line">{line}</div>
  return (
    <details className="ui-chat-step-fold">
      <summary className="ui-chat-step-line ui-chat-step-summary">
        {line}
        <Icon name="chevron-down" size={14} className="ui-chat-step-chevron" />
      </summary>
      <pre className="ui-chat-step-full" dir="ltr">
        {full}
      </pre>
    </details>
  )
}
