import { type FormEvent, useEffect, useRef, useState } from 'react'
import { api, type ConversationDetail, errorText, type ModelRef } from '../api'
import { readBuilderSession } from '../apps/builderSession'
import { type T, useT } from '../i18n'
import { Badge, type BadgeTone } from '../ui/Badge'
import { Button, ButtonLink } from '../ui/Button'
import { Heading } from '../ui/Heading'
import { Icon } from '../ui/Icon'
import { IconButton } from '../ui/IconButton'
import { Input } from '../ui/Input'
import { MenuItem, MenuLink, MoreMenu } from '../ui/Menu'
import { Notice } from '../ui/Notice'
import { Skeleton } from '../ui/Skeleton'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { AccountToolsDialog } from './AccountToolsDialog'
import { CloudSourcesDialog } from './CloudSources'
import type { ModelProvider } from './ModelPicker'
import { cliDefaultName } from './modelNames'
import { ReminderDialog } from './ReminderDialog'
import { ownerAgent, SavedAgent } from './SavedAgent'
import { ShareDialog } from './ShareDialog'
import { StartedNotesDialog } from './StartedNotes'
import { conversationListTitle } from './title'
import type { StreamStatus } from './useConversationStream'

const STATUS_LABEL = {
  connecting: 'conversations.status.connecting',
  live: 'conversations.status.live',
  reconnecting: 'conversations.status.reconnecting',
  gone: 'conversations.status.gone',
} as const satisfies Record<StreamStatus, string>

const STATUS_TONE = {
  connecting: 'neutral',
  live: 'success',
  reconnecting: 'warning',
  gone: 'danger',
} as const satisfies Record<StreamStatus, BadgeTone>

export function modelLabel(t: T, providers: ModelProvider[] | undefined, model: ModelRef | undefined) {
  if (!model) return undefined
  const cliDefault = cliDefaultName(t, model)
  if (cliDefault) return cliDefault
  const named = providers?.find((p) => p.provider === model.provider)?.models.find((m) => m.id === model.model_id)?.name
  return named ?? model.model_id
}

export function ConversationHead({
  workspace,
  backHref,
  conversation,
  failed,
  url,
  onChanged,
  buildHref,
  browserEnabled,
  browserOpen,
  onToggleBrowser,
  status,
  voiceOpen,
  onToggleVoice,
  modelName,
  hideAgent,
}: {
  workspace: number
  backHref: string
  conversation: ConversationDetail | undefined
  failed: boolean
  url: string
  onChanged: () => void
  buildHref?: string
  browserEnabled: boolean
  browserOpen: boolean
  onToggleBrowser: () => void
  status: StreamStatus
  voiceOpen: boolean
  onToggleVoice: () => void
  modelName?: string
  hideAgent?: boolean
}) {
  const t = useT()
  const agent = hideAgent ? undefined : ownerAgent(conversation)
  const archived = Boolean(conversation?.archived_at)
  const reader = Boolean(conversation) && conversation?.role !== 'owner'
  const [reminder, setReminder] = useState(false)
  const [sharing, setSharing] = useState(false)
  const [sources, setSources] = useState(false)
  const [accountTools, setAccountTools] = useState(false)
  const [startedNotes, setStartedNotes] = useState(false)
  const [editing, setEditing] = useState(false)
  const [title, setTitle] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const renameButton = useRef<HTMLButtonElement>(null)
  const saving = useRef(false)
  const lastStatus = useRef(status)
  const [recovered, setRecovered] = useState(false)
  useEffect(() => {
    setRecovered(status === 'live' && (lastStatus.current === 'reconnecting' || lastStatus.current === 'gone'))
    lastStatus.current = status
  }, [status])
  const startEditing = () => {
    if (!conversation) return
    setTitle(conversation.title)
    setError(null)
    setEditing(true)
  }

  const patch = async (body: { title?: string; archived?: boolean }) => {
    if (saving.current) return
    saving.current = true
    setBusy(true)
    setError(null)
    try {
      await api(url, { method: 'PATCH', body })
      if (body.title !== undefined) stopEditing()
      onChanged()
    } catch (e) {
      setError(errorText(e))
    } finally {
      saving.current = false
      setBusy(false)
    }
  }
  const stopEditing = () => {
    setEditing(false)
    requestAnimationFrame(() => renameButton.current?.focus())
  }
  const save = (e: FormEvent) => {
    e.preventDefault()
    if (!title.trim() || title === conversation?.title) {
      stopEditing()
      return
    }
    patch({ title })
  }

  const showBuild = Boolean(buildHref) && !archived && conversation?.role === 'owner'
  const builder = showBuild && conversation ? readBuilderSession(workspace, conversation.id) : null
  const resumeBuilder = builder?.conversationCreatedAt && builder.conversationCreatedAt === conversation?.created_at
  const showBrowser = browserEnabled && !reader
  return (
    <div className="ui-chat-head-wrap">
      <div className="ui-chat-head">
        <ButtonLink
          href={backHref}
          variant="ghost"
          icon="back"
          className="ui-chat-back"
          aria-label={t('conversations.allConversations')}
        />
        {conversation && editing && !reader ? (
          <form className="ui-chat-rename" onSubmit={save}>
            <Input
              aria-label={t('conversations.titleField')}
              dir="auto"
              value={title}
              maxLength={200}
              size="sm"
              onChange={(e) => setTitle(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Escape') {
                  e.preventDefault()
                  stopEditing()
                }
              }}
              autoFocus
            />
            <Button type="submit" size="sm" loading={busy}>
              {t('conversations.save')}
            </Button>
            <Button variant="ghost" size="sm" onClick={stopEditing}>
              {t('common.cancel')}
            </Button>
          </form>
        ) : (
          <Heading level={2} size="title" className="ui-chat-title">
            {conversation ? (
              reader ? (
                <bdi>{conversationListTitle(conversation)}</bdi>
              ) : (
                <Button
                  ref={renameButton}
                  variant="ghost"
                  className="ui-chat-title-button"
                  title={t('conversations.rename')}
                  onClick={startEditing}
                >
                  <bdi>{conversationListTitle(conversation)}</bdi>
                  <Icon name="edit" size={14} className="ui-chat-title-edit" />
                </Button>
              )
            ) : failed ? (
              t('conversations.conversation')
            ) : (
              <Skeleton width="12rem" />
            )}
          </Heading>
        )}
        {!editing && agent && <SavedAgent agent={agent} workspace={workspace} />}
        {!editing && (modelName || conversation?.origin) && (
          <span className="ui-chat-chips">
            {modelName && <Badge className="ui-chat-chip">{modelName}</Badge>}
            {conversation?.origin && (
              <Badge className="ui-chat-chip">{t(`conversations.origin.${conversation.origin.kind}`)}</Badge>
            )}
          </span>
        )}
        <span className="ui-chat-status-slot" aria-live="polite">
          {status !== 'live' ? (
            <Badge tone={STATUS_TONE[status]} dot className="ui-chat-status">
              {t(STATUS_LABEL[status])}
            </Badge>
          ) : recovered ? (
            <VisuallyHidden>{t(STATUS_LABEL.live)}</VisuallyHidden>
          ) : null}
        </span>
        {conversation && !reader && !editing && (
          <span className="ui-chat-actions">
            <IconButton icon="share" label={t('conversations.share.button')} onClick={() => setSharing(true)} />
            {!archived && (
              <IconButton
                icon="mic"
                label={t('conversations.voice.panel')}
                aria-pressed={voiceOpen}
                onClick={onToggleVoice}
              />
            )}
          </span>
        )}
        {conversation && reader && (
          <IconButton icon="bell" label={t('conversations.reminder.title')} onClick={() => setReminder(true)} />
        )}
        {(conversation && !reader) || showBuild || showBrowser ? (
          <MoreMenu>
            {conversation && !reader && (
              <MenuItem icon="edit" disabled={editing} onSelect={startEditing}>
                {t('conversations.rename')}
              </MenuItem>
            )}
            {conversation && !reader && (
              <MenuItem icon="archive" disabled={busy} onSelect={() => patch({ archived: !archived })}>
                {archived ? t('conversations.unarchive') : t('conversations.archive')}
              </MenuItem>
            )}
            {conversation && !reader && (
              <MenuItem icon="file" onSelect={() => setSources(true)}>
                {t('conversations.cloudSources.open')}
              </MenuItem>
            )}
            {conversation?.account_tools && !reader && !archived && (
              <MenuItem icon="mail" onSelect={() => setAccountTools(true)}>
                {t('conversations.accountTools.open')}
              </MenuItem>
            )}
            {conversation && !reader && (
              <MenuItem icon="sticky" onSelect={() => setStartedNotes(true)}>
                {t('conversations.memory.started.open')}
              </MenuItem>
            )}
            {conversation && !reader && (
              <MenuItem icon="bell" onSelect={() => setReminder(true)}>
                {t('conversations.reminder.title')}
              </MenuItem>
            )}
            {showBuild && buildHref && (
              <MenuLink icon="apps" href={buildHref}>
                {t(resumeBuilder ? 'apps.builder.continue' : 'apps.builder.buildHere')}
              </MenuLink>
            )}
            {showBrowser && (
              <MenuItem icon="browser" onSelect={onToggleBrowser}>
                {browserOpen ? t('conversations.hideBrowser') : t('conversations.showBrowser')}
              </MenuItem>
            )}
          </MoreMenu>
        ) : null}
      </div>
      {error && <Notice tone="danger">{error}</Notice>}
      {conversation && reminder && <ReminderDialog key={url} url={url} onClose={() => setReminder(false)} />}
      {conversation && !reader && sources && (
        <CloudSourcesDialog url={url} open={sources} onClose={() => setSources(false)} />
      )}
      {conversation?.account_tools && !reader && accountTools && (
        <AccountToolsDialog
          url={url}
          on={conversation.account_tools === 'on'}
          onChanged={onChanged}
          onClose={() => setAccountTools(false)}
        />
      )}
      {conversation && !reader && startedNotes && (
        <StartedNotesDialog
          workspace={workspace}
          url={url}
          open={startedNotes}
          onClose={() => setStartedNotes(false)}
        />
      )}
      {conversation && !reader && sharing && (
        <ShareDialog
          workspace={workspace}
          url={url}
          owner={conversation.owner.id}
          open={sharing}
          onClose={() => setSharing(false)}
          onChanged={onChanged}
        />
      )}
    </div>
  )
}
