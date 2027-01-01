import { type ReactNode, useId, useRef, useState } from 'react'
import { ApiError, api, type Conversation, cliOfProvider, type Effort, type ModelRef, ws } from '../api'
import { settledChatPreferences, useChatPreferences, useReloadOnReturn } from '../chatPreferences'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { useKept } from '../memo'
import { useMounted } from '../mounted'
import { routePath, useNavigate } from '../router'
import { SessionEnded, sameLogin } from '../session'
import { FirstUseNotice } from '../settings/AgentActivityNotice'
import { Button } from '../ui/Button'
import { Heading } from '../ui/Heading'
import { Notice } from '../ui/Notice'
import { draftKey, readDraftJson, writeDraft } from '../uiState'
import { FirstAccount } from './AccountPicker'
import { AgentPicker, useDraftAgent } from './AgentPicker'
import { AgentSetupHint } from './AgentSetupHint'
import { agentChoices } from './agentMention'
import type { FileRef } from './attachmentFiles'
import { CliPermissionsChip, PermissionMenu } from './CliPermissions'
import { Composer } from './Composer'
import { EffortMenu, effortSupported } from './EffortChip'
import { hasModelChoices, ModelPicker, type ModelProvider } from './ModelPicker'
import { ModelSetupNotice } from './ModelSetupNotice'
import { cliModelName } from './modelNames'
import { hasReadyModel } from './modelReadiness'
import { AGENT_NOTES, DefaultNotes, MODEL_NOTES, notesOf, PERMISSION_NOTES } from './NewChatDefaults'
import { sendMessage } from './sendMessage'
import { type ConversationStartRequest, createConversation } from './startConversation'

type Pending = { delegate?: boolean; conversation: number; content: string; requestId: string; files?: string }
type NeedsModel = { conversation: number; chosen?: ModelRef }

export function FirstMessage({
  workspace,
  base,
  className,
  heading,
  intro,
  suggestions = [],
  setupHint,
  setupExpected = false,
  autoFocus = false,
  onStarted,
  local,
}: {
  workspace: number
  base: string
  className: string
  heading: ReactNode
  intro?: ReactNode
  suggestions?: string[] | ((fill: (text: string) => void, ready: boolean | undefined) => ReactNode)
  setupHint?: 'above' | 'below'
  setupExpected?: boolean
  autoFocus?: boolean
  local?: {
    count: number
    headers: Record<string, string>
    check: () => void
    upload: () => Promise<FileRef[]>
    chips?: (busy: boolean) => ReactNode
  }
  onStarted?: (conversation: number) => void
}) {
  const t = useT()
  const go = useNavigate()
  const navigate = useRef(go)
  navigate.current = go
  const mounted = useMounted()
  const headingId = useId()
  const pendingKey = local ? null : draftKey('message', base, 'pending')
  const pending = useRef<Pending | null>(null)
  const preferences = useChatPreferences(workspace)
  useReloadOnReturn(preferences.reload)
  const defaults = preferences.data
  const readingDefaults = !defaults && preferences.loading
  const agent = useDraftAgent(
    workspace,
    local ? null : base,
    readingDefaults ? undefined : (defaults?.effective.agent_id ?? null),
  )
  const retry = pending.current ?? readDraftJson<Pending>(pendingKey)
  const sent = useRef<number | null>(null)
  const [needsModel, setNeedsModel] = useState<NeedsModel | null>(null)
  const [fill, setFill] = useState<{ text: string; n: number } | undefined>()
  const providers = useLoad(
    () => api<{ providers: ModelProvider[] }>(`${ws(workspace)}/models`).then((r) => r.providers),
    [workspace],
  )
  const agents = agentChoices(providers.data ?? [], (provider, model) => cliModelName(t, provider, model))
  const [picked, setPicked] = useState<ModelRef>()
  const [pickedEffort, setPickedEffort] = useState<Effort | null>()
  const [asks, setAsks] = useState(false)
  const model = picked ?? defaults?.effective.model ?? undefined
  const effort = pickedEffort === undefined ? (defaults?.effort ?? null) : pickedEffort
  const allowsAll = !asks && defaults?.effective.cli_permissions === 'allow_all'
  const permissionShown = useKept(allowsAll, base)
  const cli = cliOfProvider(model?.provider)
  const notes = defaults?.effective.notes.filter(
    (note) =>
      !(agent.picked && AGENT_NOTES.includes(note)) &&
      !(picked && MODEL_NOTES.includes(note)) &&
      !(asks && PERMISSION_NOTES.includes(note)),
  )
  const startRequest = async (
    chosen: Pick<ConversationStartRequest, 'agent_id' | 'standard_agent'>,
  ): Promise<ConversationStartRequest> => {
    const settled = defaults ?? (await settledChatPreferences(workspace))
    const start = {
      ...chosen,
      ...(picked && { model: picked }),
      ...(pickedEffort !== undefined && { effort: pickedEffort ?? ('default' as const) }),
      ...(!allowsAll && { cli_permissions: 'ask' as const }),
    }
    return { ...(settled && { defaults: 'all' as const }), ...start }
  }
  const [creating, setCreating] = useState(false)
  const hasChoices = hasModelChoices(providers.data)

  const sendFirstMessage = async (content: string, id: string, delegate = false) => {
    const same = sameLogin()
    const earlier = pending.current ?? readDraftJson<Pending>(pendingKey)
    const chosen = earlier ? {} : agent.start()
    setCreating(true)
    try {
      const refs = local ? await local.upload() : undefined
      const files = refs && JSON.stringify(refs)
      local?.check()
      const start = earlier ? {} : await startRequest(chosen)
      if (!same()) throw new SessionEnded()
      local?.check()
      const conversation =
        earlier?.conversation ??
        (
          await createConversation(workspace, start, local?.headers).catch((error: unknown) => {
            if (same() && mounted.current && chosen.agent_id && error instanceof ApiError && error.status === 404)
              throw agent.refuse()
            throw error
          })
        ).id
      if (!same()) throw new SessionEnded()
      local?.check()
      const requestId =
        earlier?.content === content && earlier.files === files && Boolean(earlier.delegate) === delegate
          ? earlier.requestId
          : id
      pending.current = { conversation, content, requestId, files, ...(delegate ? { delegate } : {}) }
      writeDraft(pendingKey, JSON.stringify(pending.current))
      try {
        const reply = await sendMessage(`${ws(workspace)}/conversations/${conversation}`, content, requestId, {
          attachments: refs,
          headers: local?.headers,
          delegate,
        })
        if (!same()) throw new SessionEnded()
        sent.current = conversation
        return reply
      } catch (err) {
        if (
          same() &&
          err instanceof ApiError &&
          ['conversation_not_found', 'conversation_archived', 'conversation_lost'].includes(err.code ?? '')
        ) {
          pending.current = null
          writeDraft(pendingKey, null)
          setNeedsModel(null)
        }
        if (same() && err instanceof ApiError && err.code === 'conversation_no_model' && mounted.current) {
          setNeedsModel((now) => (now?.conversation === conversation ? now : { conversation }))
        }
        throw err
      }
    } finally {
      if (mounted.current) setCreating(false)
    }
  }

  const startedUrl = retry && `${ws(workspace)}/conversations/${retry.conversation}`
  const started = useLoad(async () => {
    if (!startedUrl) return undefined
    const same = sameLogin()
    try {
      return await api<Conversation>(startedUrl)
    } catch (error) {
      if (!same() || !(error instanceof ApiError) || error.code !== 'conversation_not_found') throw error
      pending.current = null
      writeDraft(pendingKey, null)
      setNeedsModel(null)
      return undefined
    }
  }, [startedUrl])
  const permissionUnknown = Boolean(retry) && (!started.data || started.loading || started.error !== null)
  const recheck = () => providers.reload()
  const claim = () => (chosen: ModelRef) =>
    setNeedsModel((now) => (now && pending.current?.conversation === now.conversation ? { ...now, chosen } : now))

  const suggest = (text: string) => setFill((now) => ({ text, n: (now?.n ?? 0) + 1 }))
  const hint = setupHint && !needsModel && !picked?.account && (providers.data || !providers.error) && (
    <AgentSetupHint workspace={workspace} providers={providers.data} expected={setupExpected} />
  )
  const start = (
    <section className={className} aria-labelledby={headingId}>
      <Heading level={2} id={headingId}>
        {heading}
      </Heading>
      {intro}
      <FirstUseNotice workspace={workspace} />
      {!retry && !defaults && preferences.error && (
        <Notice
          tone="warning"
          action={
            <Button size="sm" onClick={preferences.reload}>
              {t('app.tryAgain')}
            </Button>
          }
        >
          {t('conversations.defaults.readFailed')}
        </Notice>
      )}
      {retry && started.error && (
        <Notice
          tone="danger"
          action={
            <Button size="sm" onClick={started.reload}>
              {t('app.tryAgain')}
            </Button>
          }
        >
          <p>{t('conversations.defaults.startedFailed')}</p>
          <p>{started.error}</p>
        </Notice>
      )}
      <DefaultNotes workspace={workspace} notes={retry ? notesOf(started.data) : notes} />
      {retry && started.data?.owner_only && <Notice>{t('conversations.share.ownerOnly')}</Notice>}
      {setupHint === 'above' && hint}
      {needsModel && (
        <ModelSetupNotice
          workspace={workspace}
          providers={providers.data}
          error={providers.error}
          onRetry={recheck}
          onCheckAgain={recheck}
        />
      )}
      {Array.isArray(suggestions) && suggestions.length > 0 && (
        <ul className="ui-chat-suggestions" aria-label={t('conversations.start.examples')}>
          {suggestions.map((text) => (
            <li key={text}>
              <Button size="sm" onClick={() => suggest(text)}>
                {text}
              </Button>
            </li>
          ))}
        </ul>
      )}
      <Composer
        workspace={workspace}
        base={base}
        agents={agents}
        skillContext={
          retry
            ? { conversation: retry.conversation }
            : agent.waiting || agent.stale || agent.unresolved
              ? null
              : { agent: agent.agent?.id }
        }
        canNote={false}
        canDelegate={Boolean(onStarted)}
        restoreDelegate={Boolean(retry?.delegate)}
        autoFocus={autoFocus}
        fill={fill}
        sendFirstMessage={sendFirstMessage}
        held={permissionUnknown}
        onSendFailed={started.reload}
        local={local}
        onSent={() => {
          const id = sent.current
          agent.clear()
          pending.current = null
          writeDraft(pendingKey, null)
          setNeedsModel(null)
          if (mounted.current && id !== null) {
            onStarted?.(id)
            navigate.current(routePath({ workspace, section: 'conversations', item: String(id) }))
          }
        }}
      >
        <AgentPicker workspace={workspace} draft={retry ? undefined : agent} disabled={creating} retry={!!retry} />
        {!needsModel && providers.data?.some((p) => p.scope === 'cli') && !retry && (
          <FirstAccount
            workspace={workspace}
            providers={providers.data}
            current={model}
            onChange={(m) => setPicked(m.provider ? m : undefined)}
            disabled={creating || !!pending.current}
          />
        )}
        {!retry && !readingDefaults && providers.data && hasChoices && (
          <ModelPicker
            workspace={workspace}
            providers={providers.data}
            current={model}
            unset={t('conversations.model.default')}
            onPick={setPicked}
            disabled={creating}
            onOpen={providers.reload}
          />
        )}
        {!retry && !readingDefaults && effortSupported(providers.data, model) && (
          <EffortMenu workspace={workspace} current={effort} disabled={creating} onPick={setPickedEffort} />
        )}
        {!retry && !readingDefaults && (cli || permissionShown) && (
          <PermissionMenu
            workspace={workspace}
            cli={cli}
            allowAll={allowsAll}
            mayAllow={defaults?.effective.cli_permissions === 'allow_all'}
            disabled={creating}
            onPick={(on) => setAsks(!on)}
          />
        )}
        {startedUrl && started.data?.cli_permissions && (
          <CliPermissionsChip
            conversation={started.data}
            url={startedUrl}
            cli={cliOfProvider(needsModel?.chosen?.provider)}
            disabled={creating}
            onChanged={started.reload}
          />
        )}
        {needsModel && providers.data && hasChoices && (
          <ModelPicker
            workspace={workspace}
            url={`${ws(workspace)}/conversations/${needsModel.conversation}/model`}
            providers={providers.data}
            current={needsModel.chosen}
            claim={claim}
            disabled={false}
            ownLogins
            onOpen={providers.reload}
          />
        )}
      </Composer>
      {setupHint === 'below' && hint}
    </section>
  )
  if (typeof suggestions !== 'function') return start
  return (
    <>
      {start}
      {suggestions(suggest, providers.data && hasReadyModel(providers.data))}
    </>
  )
}
