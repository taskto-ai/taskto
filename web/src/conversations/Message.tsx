import type { ReactNode } from 'react'
import type { Space } from '../api'
import { useT } from '../i18n'
import { type LinkHandler, Markdown } from '../markdown'
import { type MentionPerson, mentionNames } from '../mentions'
import { inAppPath, Link, routePath, useOpenBeside } from '../router'
import { Notice } from '../ui/Notice'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { SentFiles } from './Attach'
import { leadingAgent } from './agentMention'
import type { Changed } from './changes'
import type { TurnFiles } from './cliFiles'
import { ToolRuns } from './ToolLine'
import { TurnChanges } from './TurnChanges'
import { TurnFilesLine } from './TurnFiles'
import type { ChatMessage, ToolUse } from './transcript'

const humanMention = /(?<!\\)((?:\\\\)*)@\[[^\][\\\n]{1,200}\]\(user:([0-9]{1,18})\)/g

function renderHumanMentions(text: string, people: MentionPerson[], formerMember: string): ReactNode {
  const { names } = mentionNames(people, formerMember)
  const parts: ReactNode[] = []
  let from = 0
  for (const match of text.matchAll(humanMention)) {
    const start = match.index + match[1].length
    const id = match[2].replace(/^0+(?=\d)/, '')
    parts.push(text.slice(from, start))
    parts.push(
      <span key={start} className="tt-mention">
        {`@${names.get(id) ?? formerMember}`}
      </span>,
    )
    from = match.index + match[0].length
  }
  if (from === 0) return text
  parts.push(text.slice(from))
  return parts
}

export function Message({
  message,
  people = [],
  workspace,
  apps,
  changes,
  files,
  spaces,
  showToolInput = false,
  showProviderText = false,
}: {
  message: ChatMessage
  people?: MentionPerson[]
  workspace: number
  apps: Set<ToolUse>
  changes?: Changed[]
  files?: TurnFiles
  spaces?: ReadonlyMap<number, Space>
  showToolInput?: boolean
  showProviderText?: boolean
}) {
  const t = useT()
  const { beside } = useOpenBeside()
  const onLink: LinkHandler = (href) => {
    const path = inAppPath(href, workspace)
    return path === null ? null : () => beside(path)
  }
  if (message.role === 'note') {
    return (
      <article className="ui-chat-msg" data-role="note">
        <p className="ui-chat-note-label">{t('conversations.note.hidden')}</p>
        <div className="ui-chat-markdown">
          <Markdown text={message.text} headingShift={2} lineBreaks onLink={onLink} />
        </div>
      </article>
    )
  }
  if (message.role === 'user') {
    const agent = leadingAgent(message.text)
    const text = agent?.rest ?? message.text
    return (
      <article className="ui-chat-msg" data-role="user">
        <VisuallyHidden>{t('conversations.you')}</VisuallyHidden>
        {message.text && (
          <div className="ui-chat-msg-text">
            {agent && (
              <span className="ui-chat-agent-chip" title={t('conversations.agentChip', { agent: agent.label })}>
                {`@${agent.label}`}
              </span>
            )}
            {agent && text && ' '}
            {renderHumanMentions(text, people, t('conversations.formerMember'))}
          </div>
        )}
        {message.attached && message.attached.length > 0 && (
          <ul className="ui-chat-attached" aria-label={t('conversations.attachedLabel')}>
            {message.attached.map((a) => (
              <li key={a.conversation}>
                <Link
                  className="ui-chat-attached-chip"
                  href={routePath({
                    workspace,
                    section: 'conversations',
                    item: String(a.conversation),
                  })}
                >
                  {t('conversations.attached', {
                    title: a.title || `#${a.conversation}`,
                  })}
                </Link>
              </li>
            ))}
          </ul>
        )}
        {message.files && message.files.length > 0 && <SentFiles files={message.files} workspace={workspace} />}
        {message.error && <Notice tone="danger">{message.error}</Notice>}
      </article>
    )
  }
  return (
    <article className="ui-chat-msg" data-role="assistant" aria-busy={message.pending || undefined}>
      <div className="ui-chat-msg-body">
        <VisuallyHidden>{t('conversations.agent')}</VisuallyHidden>
        {message.text && (
          <div className="ui-chat-markdown">
            <Markdown text={message.text} headingShift={2} lineBreaks onLink={onLink} />
          </div>
        )}
        <ToolRuns tools={message.tools} workspace={workspace} apps={apps} showToolInput={showToolInput} />
        {changes && <TurnChanges changes={changes} workspace={workspace} />}
        {files && <TurnFilesLine files={files} workspace={workspace} spaces={spaces} />}
        {message.pending && !message.text && <span className="ui-chat-pending">{'…'}</span>}
        {message.error && <ReplyError message={message} showProviderText={showProviderText} />}
      </div>
    </article>
  )
}

function ReplyError({ message, showProviderText }: { message: ChatMessage; showProviderText: boolean }) {
  const t = useT()
  return (
    <Notice tone="danger">
      <p className="ui-chat-failed-text">{message.error}</p>
      {showProviderText && message.detail && (
        <p className="ui-chat-failed-detail">{t('conversations.failed.detail', { detail: message.detail })}</p>
      )}
    </Notice>
  )
}
