import { useT } from '../i18n'
import { type LinkHandler, Markdown } from '../markdown'
import { type MentionPerson, mentionNames } from '../mentions'
import { inAppPath, Link, routePath, useOpenBeside } from '../router'
import { AgentDot } from '../ui/AgentDot'
import { Notice } from '../ui/Notice'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { leadingAgent } from './agentMention'
import type { Changed } from './changes'
import { SpeakButton } from './Speech'
import { ToolLine } from './ToolLine'
import { TurnChanges } from './TurnChanges'
import type { ChatMessage, ToolUse } from './transcript'

export function Message({
  message,
  people = [],
  workspace,
  apps,
  changes,
}: {
  message: ChatMessage
  people?: MentionPerson[]
  workspace: number
  apps: Set<ToolUse>
  changes?: Changed[]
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
    return (
      <article className="ui-chat-msg" data-role="user">
        <VisuallyHidden>{t('conversations.you')}</VisuallyHidden>
        {message.text && (
          <div className="ui-chat-msg-text">
            {agent ? (
              <>
                <span className="ui-chat-agent-chip" title={t('conversations.agentChip', { agent: agent.label })}>
                  {`@${agent.label}`}
                </span>
                {agent.rest && (
                  <>
                    {' '}
                    {/\(user:[0-9]{1,18}\)/.test(agent.rest) ? (
                      <Markdown
                        text={agent.rest}
                        mentions={mentionNames(people, t('conversations.formerMember'))}
                        lineBreaks
                      />
                    ) : (
                      agent.rest
                    )}
                  </>
                )}
              </>
            ) : /\(user:[0-9]{1,18}\)/.test(message.text) ? (
              <Markdown
                text={message.text}
                mentions={mentionNames(people, t('conversations.formerMember'))}
                lineBreaks
              />
            ) : (
              message.text
            )}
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
        {message.error && <Notice tone="danger">{message.error}</Notice>}
      </article>
    )
  }
  return (
    <article className="ui-chat-msg" data-role="assistant" aria-busy={message.pending || undefined}>
      <AgentDot className="ui-chat-msg-dot" />
      <div className="ui-chat-msg-body">
        <VisuallyHidden>{t('conversations.agent')}</VisuallyHidden>
        {message.text && (
          <div className="ui-chat-markdown">
            <Markdown text={message.text} headingShift={2} lineBreaks onLink={onLink} />
          </div>
        )}
        {message.text && !message.pending && (
          <SpeakButton key={message.text} messageKey={message.key} text={message.text} />
        )}
        {message.tools.map((tool) => (
          <ToolLine key={tool.id} tool={tool} workspace={workspace} launched={apps.has(tool)} />
        ))}
        {changes && <TurnChanges changes={changes} workspace={workspace} />}
        {message.pending && !message.text && <span className="ui-chat-pending">{'…'}</span>}
        {message.error && <Notice tone="danger">{message.error}</Notice>}
      </div>
    </article>
  )
}
