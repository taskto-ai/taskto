import { type ReactNode, useMemo } from 'react'
import type { ActivityDisplay, Space } from '../api'
import { useT } from '../i18n'
import { LinkCard, RemoteMediaContext } from '../linkpreview/RemotePreview'
import { type LinkHandler, Markdown, soleLink } from '../markdown'
import { type MentionPerson, mentionNames } from '../mentions'
import { inAppPath, Link, routePath, useOpenBeside } from '../router'
import { sessionUser } from '../session'
import { Avatar } from '../ui/Avatar'
import { Icon } from '../ui/Icon'
import { Notice } from '../ui/Notice'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { SentFiles } from './Attach'
import { leadingAgent } from './agentMention'
import { CHIP_ICONS } from './ChipMirror'
import type { Changed } from './changes'
import { type Chip, chipView, sentChipPath } from './chips'
import type { TurnFiles } from './cliFiles'
import { ReplyMarkdown } from './ReplyMarkdown'
import { NamedPictures, SavedPictures } from './SavedPictures'
import { showHidden } from './suggestions'
import { shownTools, ToolRuns } from './ToolLine'
import { TurnChanges } from './TurnChanges'
import { TurnFilesLine } from './TurnFiles'
import type { ChatMessage, ToolUse } from './transcript'
import { WorkingLine } from './WorkingLine'
import './Suggestions.css'

const humanMention = /(?<!\\)((?:\\\\)*)@\[([^\][\\\n]{1,200})\]\(user:([0-9]{1,18})\)/g

function renderHumanMentions(text: string, people: MentionPerson[], formerMember: string): ReactNode {
  const { names } = mentionNames(people, formerMember)
  const parts: ReactNode[] = []
  let from = 0
  for (const match of text.matchAll(humanMention)) {
    const start = match.index + match[1].length
    const id = match[3].replace(/^0+(?=\d)/, '')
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

function renderSentText(
  text: string,
  workspace: number,
  people: MentionPerson[],
  formerMember: string,
  open: (path: string) => void,
): ReactNode {
  const chips = chipView(text, workspace)
    .chips.map((chip) => ({ chip, path: sentChipPath(chip, workspace) }))
    .filter((c): c is { chip: Chip; path: string } => c.path !== null)
  if (chips.length === 0) return renderHumanMentions(text, people, formerMember)
  const parts: ReactNode[] = []
  let at = 0
  for (const { chip, path } of chips) {
    if (chip.rawStart > at) parts.push(renderHumanMentions(text.slice(at, chip.rawStart), people, formerMember))
    parts.push(
      <Link key={chip.rawStart} href={path} open={() => open(path)} className="ui-chat-sent-chip" data-kind={chip.kind}>
        <Icon name={CHIP_ICONS[chip.kind]} size={16} className="ui-chat-sent-chip-icon" />
        {chip.label}
      </Link>,
    )
    at = chip.rawEnd
  }
  if (at < text.length) parts.push(renderHumanMentions(text.slice(at), people, formerMember))
  return parts
}

function RemoteMedia({ workspace, children }: { workspace: number; children: ReactNode }) {
  const remote = useMemo(() => ({ workspace }), [workspace])
  return <RemoteMediaContext.Provider value={remote}>{children}</RemoteMediaContext.Provider>
}

function SentPreviews({ text, workspace }: { text: string; workspace: number }) {
  const links = new Set(text.split('\n').flatMap((line) => soleLink(line) ?? []))
  if (links.size === 0) return null
  return (
    <RemoteMedia workspace={workspace}>
      {[...links].map((url) => (
        <LinkCard key={url} url={url} />
      ))}
    </RemoteMedia>
  )
}

export function Message({
  message,
  steps = message.tools,
  live,
  waiting,
  people = [],
  peopleKnown = true,
  workspace,
  apps,
  changes,
  files,
  saved,
  spaces,
  showToolInput = false,
  showProviderText = false,
  activity = 'collapsed',
  retrying = false,
}: {
  message: ChatMessage
  steps?: ToolUse[]
  live?: boolean
  waiting?: ReadonlySet<string>
  people?: MentionPerson[]
  peopleKnown?: boolean
  workspace: number
  apps: Set<ToolUse>
  changes?: Changed[]
  files?: TurnFiles
  saved?: TurnFiles
  spaces?: ReadonlyMap<number, Space>
  showToolInput?: boolean
  showProviderText?: boolean
  activity?: ActivityDisplay
  retrying?: boolean
}) {
  const t = useT()
  const { beside } = useOpenBeside()
  const onLink: LinkHandler = (href) => {
    const path = inAppPath(href, workspace)
    if (path === null) return null
    return () => beside(path)
  }
  const other = message.author !== undefined && message.author !== sessionUser()
  const author = other ? people.find((p) => p.id === message.author)?.name : undefined
  const label = message.copied
    ? t(message.role === 'assistant' ? 'conversations.share.copiedReply' : 'conversations.share.copiedMessage')
    : other
      ? (author ?? t('conversations.share.unknownAuthor'))
      : null
  const byline = label && (
    <div className="ui-chat-author">
      {author && <Avatar size="sm" name={author} decorative />}
      <bdi>{label}</bdi>
    </div>
  )
  if (message.role === 'note') {
    return (
      <article className="ui-chat-msg" data-role="note">
        {byline}
        <p className="ui-chat-note-label">{t('conversations.note.hidden')}</p>
        <div className="ui-chat-markdown">
          <RemoteMedia workspace={workspace}>
            <Markdown text={message.text} headingShift={2} lineBreaks onLink={onLink} />
          </RemoteMedia>
        </div>
      </article>
    )
  }
  if (message.role === 'user') {
    const missing = t(peopleKnown ? 'conversations.formerMember' : 'conversations.share.unknownAuthor')
    const suggested = message.suggested
    if (message.plain) {
      return (
        <article className="ui-chat-msg" data-role="user" data-other={Boolean(label) || undefined}>
          {byline ?? <VisuallyHidden>{t('conversations.you')}</VisuallyHidden>}
          {suggested && (
            <p className="ui-chat-suggested-by">
              {suggested.by === sessionUser()
                ? t('conversations.suggest.sentMine')
                : t('conversations.suggest.sentFrom', {
                    name: people.find((p) => p.id === suggested.by)?.name ?? missing,
                  })}
            </p>
          )}
          <div className="ui-chat-msg-text" dir="auto">
            {showHidden(message.text)}
          </div>
          {message.error && <Notice tone="danger">{message.error}</Notice>}
        </article>
      )
    }
    const agent = leadingAgent(message.text)
    const text = agent?.rest ?? message.text
    return (
      <article className="ui-chat-msg" data-role="user" data-other={Boolean(label) || undefined}>
        {byline ?? <VisuallyHidden>{t('conversations.you')}</VisuallyHidden>}
        {message.text && (
          <div className="ui-chat-msg-text">
            {agent && (
              <span className="ui-chat-agent-chip" title={t('conversations.agentChip', { agent: agent.label })}>
                {`@${agent.label}`}
              </span>
            )}
            {agent && text && ' '}
            {message.copied
              ? text.replace(humanMention, '$1@$2')
              : renderSentText(text, workspace, people, missing, beside)}
          </div>
        )}
        <SentPreviews text={text} workspace={workspace} />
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
  const shown = shownTools(steps, activity)
  const hides = shownTools(message.tools, activity).length < message.tools.length
  const working = message.pending && (!message.text || (hides && message.tools.some((tool) => tool.running)))
  const nothing = !message.text && !message.pending && !message.stopped && !message.error && !changes && !files
  if (shown.length === 0 && nothing) return null
  return (
    <article className="ui-chat-msg" data-role="assistant" aria-busy={message.pending || undefined}>
      <div className="ui-chat-msg-body">
        {byline ?? <VisuallyHidden>{t('conversations.agent')}</VisuallyHidden>}
        {message.text && (
          <NamedPictures files={saved} workspace={workspace} spaces={spaces}>
            <RemoteMedia workspace={workspace}>
              <ReplyMarkdown text={message.text} streaming={message.pending} onLink={onLink} />
            </RemoteMedia>
          </NamedPictures>
        )}
        <ToolRuns
          tools={steps}
          live={live}
          waiting={waiting}
          workspace={workspace}
          apps={apps}
          showToolInput={showToolInput}
          activity={activity}
        />
        {changes && <TurnChanges changes={changes} workspace={workspace} />}
        {files && <SavedPictures files={files} workspace={workspace} />}
        {files && <TurnFilesLine files={files} workspace={workspace} spaces={spaces} />}
        {working && (
          <p className="ui-chat-working">
            <WorkingLine />
          </p>
        )}
        {message.stopped && <p className="ui-chat-stopped">{t('conversations.stopped')}</p>}
        {message.error && <ReplyError message={message} showProviderText={showProviderText} retrying={retrying} />}
      </div>
    </article>
  )
}

function ReplyError({
  message,
  showProviderText,
  retrying,
}: {
  message: ChatMessage
  showProviderText: boolean
  retrying: boolean
}) {
  const t = useT()
  const tries = message.tries ?? 1
  const attempts = [...(message.earlier ?? []), ...(message.detail ? [message.detail] : [])].map((said, i) => ({
    id: `${message.key}.${i}`,
    said,
  }))
  const more = showProviderText && attempts.length > 0 && (
    <details className="ui-chat-failed-more">
      <summary>{t('conversations.failed.more')}</summary>
      <ol className="ui-chat-failed-attempts">
        {attempts.map(({ id, said }) => (
          <li key={id}>{t('conversations.failed.detail', { detail: said })}</li>
        ))}
      </ol>
    </details>
  )
  if (retrying && message.failure) {
    return (
      <Notice tone="warning" title={t('conversations.failed.retrying')}>
        <p className="ui-chat-failed-text">{t(`conversations.failed.now.${message.failure}`)}</p>
        {tries > 1 && <p className="ui-chat-failed-tries">{t('conversations.failed.tries', { count: tries })}</p>}
        {more}
      </Notice>
    )
  }
  return (
    <Notice tone="danger">
      <p className="ui-chat-failed-text">{message.error}</p>
      {tries > 1 && <p className="ui-chat-failed-tries">{t('conversations.failed.tries', { count: tries })}</p>}
      {more}
    </Notice>
  )
}
