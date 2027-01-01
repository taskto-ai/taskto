import { useCallback, useEffect, useEffectEvent, useMemo, useRef, useState } from 'react'
import {
  ApiError,
  api,
  BROWSER,
  type BrowserStatus,
  CLI_ACCOUNTS,
  type CliAccounts,
  type ConversationDetail,
  type ConversationListItem,
  type ConversationMembers,
  cliOfProvider,
  forAccount,
  ws,
} from '../api'
import { BrowserPanel } from '../browser/BrowserPanel'
import { useComputers, whereOf } from '../browser/computers'
import { HelpCard } from '../browser/HelpCard'
import { useChatPreferences } from '../chatPreferences'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { useChanged, useKept } from '../memo'
import type { MentionPerson } from '../mentions'
import { sameSession, sessionUser } from '../session'
import { useFirstUseNotice } from '../settings/AgentActivityNotice'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { availableAccounts, ConversationAccount, usePersonalAccounts } from './AccountPicker'
import { AgentPicker } from './AgentPicker'
import { useAttachments } from './Attach'
import { agentChoices } from './agentMention'
import { runningCalls, waitingSteps } from './approvalCall'
import { ChatTranscript } from './ChatTranscript'
import { ChildStrip, ParentBanner, useChildAccounts, useFamily } from './Children'
import { CliPermissionsChip, CliQuestions, useCliQuestions } from './CliPermissions'
import { Composer } from './Composer'
import { ContextMeter, contextWindowOf, engineOfLastTurn } from './ContextMeter'
import { ContinueBar } from './ContinueBar'
import { ConversationHead, modelLabel } from './ConversationHead'
import { ConversationStart } from './ConversationStart'
import { DefaultNotes, notesOf } from './NewChatDefaults'
import { NodeWaitOffer } from './NodeWaitOffer'
import { ownerAgent } from './SavedAgent'
import { useChatPresence } from './useChatPresence'
import './Conversations.css'
import { EffortChip, effortSupported } from './EffortChip'
import { GuestNotice } from './GuestNotice'
import { HeldPartsNotice } from './HeldPartsNotice'
import { type History, useHistory } from './history'
import { KeyRequest } from './KeyRequest'
import { hasModelChoices, ModelPicker, type ModelProvider, type ModelRef } from './ModelPicker'
import { ModelSetupNotice } from './ModelSetupNotice'
import { cliModelName } from './modelNames'
import { beingRead, withoutComputers } from './modelReadiness'
import { ReconnectBanner, reconnectAccount } from './ReconnectBanner'
import { SpeechScope } from './Speech'
import { StateNotices, StreamState } from './StateNotices'
import { SuggestBox } from './SuggestBox'
import { SuggestionTray } from './SuggestionTray'
import { lastSavedApp, liveApps } from './savedApps'
import { useSuggestions } from './suggestions'
import { conversationListTitle } from './title'
import { type AppRef, pendingHelp, type ToolUse, transcript } from './transcript'
import { Unarchive } from './Unarchive'
import { type EventSourceFactory, useConversationStream } from './useConversationStream'
import { useModelBeingRead } from './useModelBeingRead'
import { useTurns } from './useTurns'
import { VoiceMode } from './VoiceMode'

const REFUSED = new Set([403, 404, 410])

export function ConversationView({
  rows,
  workspace,
  id,
  backHref,
  onChanged,
  refresh = 0,
  streams,
  buildHref,
  embedApps = true,
  onSavedApp,
  savedAfter,
  onTitle,
}: {
  rows?: ConversationListItem[]
  workspace: number
  id: number
  backHref: string
  onChanged: () => void
  refresh?: number
  streams?: EventSourceFactory
  buildHref?: string
  embedApps?: boolean
  onSavedApp?: (app: AppRef, save: string) => void
  savedAfter?: number
  onTitle?: (id: number, title: string) => void
}) {
  const t = useT()
  const format = useFormat()
  const base = `${ws(workspace)}/conversations/${id}`
  const [refused, setRefused] = useState(false)
  const reads = useRef(0)
  const meta = useLoad(() => {
    const read = ++reads.current
    return api<ConversationDetail>(base).then(
      (c) => {
        if (read === reads.current) setRefused(false)
        return c
      },
      (e: unknown) => {
        if (read === reads.current) setRefused(e instanceof ApiError && REFUSED.has(e.status))
        throw e
      },
    )
  }, [base])
  const reloadAfterRename = useEffectEvent(() => meta.reload())
  useEffect(() => {
    if (refresh > 0) reloadAfterRename()
  }, [refresh])
  const shownTitle = meta.data?.id === id ? conversationListTitle(meta.data) : null
  const reportTitle = useEffectEvent((title: string) => onTitle?.(id, title))
  useEffect(() => {
    if (shownTitle !== null) reportTitle(shownTitle)
  }, [shownTitle])
  const members = useLoad(
    () =>
      api<ConversationMembers>(`${base}/members`).then(
        (r) => ({ base, members: r.members ?? [], viewing: r.viewing ?? [] }),
        () => ({ base, members: [], viewing: [] as number[], failed: true }),
      ),
    [base],
  )
  const { view, status } = useConversationStream(`${base}/events`, streams)
  const unreadable = (refused && !meta.data) || status === 'gone'
  const people =
    refused || unreadable
      ? []
      : [
          ...(meta.data?.id === id ? [meta.data.owner] : []),
          ...(members.data?.base === base ? members.data.members.map((m) => m.user) : []),
        ]
  const viewers = people.filter((p) => members.data?.base === base && members.data.viewing?.includes(p.id))
  const reloadMembers = members.reload
  useEffect(() => {
    if (status !== 'live') return
    reloadMembers()
    const timer = window.setInterval(reloadMembers, 30_000)
    window.addEventListener('focus', reloadMembers)
    return () => {
      window.clearInterval(timer)
      window.removeEventListener('focus', reloadMembers)
    }
  }, [status, reloadMembers])
  const reloadMeta = meta.reload
  const myRole =
    members.data?.base === base ? members.data.members.find((m) => m.user.id === sessionUser())?.role : undefined
  useEffect(() => {
    if (myRole && meta.data?.role && myRole !== meta.data.role) reloadMeta()
  }, [myRole, meta.data?.role, reloadMeta])
  const metaFailed = Boolean(meta.error)
  const retryMeta = useEffectEvent(() => {
    if (metaFailed) reloadMeta()
  })
  useEffect(() => {
    if (status === 'live') retryMeta()
  }, [status])
  const keepTurns = useRef<(forBase: string, value: unknown) => void>(() => {})
  const loadPage = useCallback(
    (before: number) => {
      const same = sameSession()
      const user = sessionUser()
      return api<History & { turns?: unknown }>(
        `${base}/entries?before=${before}`,
        user === null ? {} : { headers: forAccount(user) },
      ).then((page) => {
        if (same()) keepTurns.current(base, page.turns)
        return page
      })
    },
    [base],
  )
  const older = useHistory(view, loadPage)
  const { messages, lastEntry, running, truncated } = transcript(
    view && older.history
      ? {
          ...view,
          entries: older.history.entries,
          before: older.history.before,
        }
      : view,
  )
  const { turns, addTurns } = useTurns(base, Boolean(view), running, lastEntry)
  keepTurns.current = addTurns
  const membersKnown = members.data?.base === base && !('failed' in members.data)
  const lastMembers = useRef({ base, known: false, people: [] as MentionPerson[] })
  if (lastMembers.current.base !== base) lastMembers.current = { base, known: false, people: [] }
  if (membersKnown && members.data) {
    lastMembers.current = { base, known: true, people: members.data.members.map((m) => m.user) }
  }
  const authors = refused || unreadable || membersKnown ? people : [...people, ...lastMembers.current.people]
  const archived = Boolean(meta.data?.archived_at)
  const reachable = meta.data?.id === id && !unreadable && !refused
  const mayDecide = reachable && meta.data?.role === 'owner' && lastMembers.current.people.length > 0
  const maySuggest = reachable && meta.data?.role === 'viewer'
  const suggestions = useSuggestions(base, maySuggest || mayDecide, status === 'live', lastEntry)
  const archivedElsewhere = suggestions.archived !== null && suggestions.archived !== archived
  useEffect(() => {
    if (archivedElsewhere && suggestions.read > 0) reloadMeta()
  }, [archivedElsewhere, suggestions.read, reloadMeta])
  const [traySlot, setTraySlot] = useState<HTMLElement | null>(null)
  const lastUserMessage = messages.findLast((m) => m.role === 'user')
  const focusChat = () => {
    const chat = chatElement.current
    const next =
      chat?.querySelector<HTMLElement>('.ui-chat-input:enabled') ??
      chat?.querySelector<HTMLElement>('.ui-chat-transcript')
    next?.focus()
  }
  const readOnly = meta.data?.role !== 'owner'
  const notice = useFirstUseNotice(
    workspace,
    !readOnly && !archived && !unreadable && Boolean(view) && messages.length === 0,
  )
  const hideAgent = readOnly || refused || unreadable || meta.data?.id !== id || Boolean(myRole)
  const canPost = meta.data?.role === 'owner' || meta.data?.role === 'participant'
  const unavailableComposer = unreadable && !meta.data
  const attachments = useAttachments({
    workspace,
    base,
    owner: meta.data?.role === 'owner',
    shared: members.data?.base === base && !('failed' in members.data) ? members.data.members.length > 0 : null,
  })
  const apps = embedApps ? liveApps(messages) : new Set<ToolUse>()
  const saved = lastSavedApp(messages, savedAfter)
  const savedKey = saved?.save
  const tellSaved = useEffectEvent(() => {
    if (saved) onSavedApp?.(saved.app, saved.save)
  })
  useEffect(() => {
    if (savedKey !== undefined) tellSaved()
  }, [savedKey])

  const providers = useLoad(
    () => api<{ providers: ModelProvider[] }>(`${ws(workspace)}/models`).then((r) => r.providers),
    [workspace],
  )
  const [picked, setPicked] = useState<{
    base: string
    model: ModelRef
  } | null>(null)
  const ordering = useRef({ base, next: 0, shown: 0, changed: 0 })
  if (ordering.current.base !== base) ordering.current = { base, next: 0, shown: 0, changed: 0 }
  const claimModel = () => {
    const order = ordering.current
    const mine = ++order.next
    const choose = (m: ModelRef) => {
      if (ordering.current !== order || mine < order.changed) return false
      order.changed = mine
      order.shown = ++order.next
      setPicked({ base, model: m })
      return true
    }
    return choose
  }
  const [modelRead, setModelRead] = useState<{ base: string; state: 'none' | 'failed' } | null>(null)
  const startRead = (afterMention = true) => {
    const order = ordering.current
    const mine = ++order.next
    return () => {
      if (ordering.current !== order || mine < order.shown) return
      api<ModelRef>(`${base}/model`).then(
        (model) => {
          if (ordering.current !== order || mine < order.shown) return
          order.shown = mine
          if (afterMention) order.changed = mine
          setModelRead(null)
          setPicked({ base, model })
        },
        (e: unknown) => {
          if (ordering.current !== order || mine < order.shown) return
          if (e instanceof ApiError && REFUSED.has(e.status)) setModelRead(null)
          else
            setModelRead({
              base,
              state: e instanceof ApiError && e.code === 'conversation_no_model' ? 'none' : 'failed',
            })
        },
      )
    }
  }
  const readModel = useEffectEvent((forBase: string) => {
    if (forBase === base) startRead(false)()
  })
  useEffect(() => {
    readModel(base)
  }, [base])
  const hasView = Boolean(view)
  useEffect(() => {
    if (hasView && !running && lastEntry !== undefined) readModel(base)
  }, [base, hasView, running, lastEntry])
  const refreshMeta = useEffectEvent(() => {
    if (meta.data?.role === 'owner' && !meta.data.owner_only) meta.reload()
  })
  const ranBefore = useRef('')
  useEffect(() => {
    if (running) ranBefore.current = base
    else if (ranBefore.current === base) {
      ranBefore.current = ''
      refreshMeta()
    }
  }, [base, running])
  const [continuing, setContinuing] = useState(false)
  const model = picked?.base === base ? picked.model : undefined
  const recoverable = !readOnly && !archived && !unreadable && !model
  const modelState = modelRead?.base === base ? modelRead.state : null
  const noModel = recoverable && modelState === 'none'
  const modelFailed = recoverable && modelState === 'failed'
  const hasChoices = hasModelChoices(providers.data)
  const checkModelAgain = () => {
    providers.reload()
    startRead(false)()
  }
  const usesCli = !readOnly && Boolean(cliOfProvider(model?.provider) || providers.data?.some((p) => p.scope === 'cli'))
  const cli = useLoad(() => (usesCli ? api<CliAccounts>(CLI_ACCOUNTS) : Promise.resolve(null)), [usesCli])
  const asks = messages.reduce((n, m) => n + m.tools.filter((t) => t.cli && t.output?.includes('⚠')).length, 0)
  const preferences = useChatPreferences(workspace)
  const permissionShown = useKept(meta.data?.cli_permissions === 'allow_all', base)
  const cliName = readOnly ? undefined : cliOfProvider(model?.provider)
  const personal = usePersonalAccounts(workspace, !!cliName && meta.data?.role === 'owner')
  const accounts = personal && !cli.error ? availableAccounts(cli.data, providers.data ?? []) : []
  const accountUsable = !model?.account || !cli.data || accounts.some((a) => a.selection === model.account)
  const cliTurnChanged = useChanged(`${asks}:${running}`)
  if (cliTurnChanged && cliName) cli.reload()
  const reconnect = reconnectAccount(model, cli.data)
  const questionLines = messages.reduce(
    (n, m) => n + m.tools.reduce((k, t) => k + (t.cli ? (t.output?.match(/^(\? | {2}[✓✗] )/gm)?.length ?? 0) : 0), 0),
    0,
  )

  const askable = !readOnly && !archived && meta.data?.role === 'owner'
  const chatElement = useRef<HTMLElement>(null)
  useChatPresence(base, askable && meta.data?.id === id, chatElement)
  const waitingCalls = useMemo(() => runningCalls(messages), [messages])
  const questions = useCliQuestions(base, `${questionLines}-${running}`, running, Boolean(cliName) || askable)
  const waiting = useMemo(
    () => (askable ? waitingSteps(waitingCalls, questions.data?.requests ?? []) : undefined),
    [askable, waitingCalls, questions.data],
  )
  const asking = Boolean(cliName) && (questions.data?.requests.length ?? 0) > 0

  const browser = useLoad(() => api<BrowserStatus>(BROWSER), [])
  const computers = useComputers()
  const where = whereOf(browser, computers)
  const [voiceOpen, setVoiceOpen] = useState(false)
  const [browserOpen, setBrowserOpen] = useState(false)
  const [takeOver, setTakeOver] = useState(false)
  const [locating, setLocating] = useState(false)
  const help = readOnly ? null : pendingHelp(messages)
  const helpChanged = useChanged(JSON.stringify([help?.message ?? null, running]))
  if (helpChanged && help) browser.reload()
  const changed = () => {
    meta.reload()
    members.reload()
    onChanged()
  }
  const [sends, setSends] = useState(0)
  const asked = () => {
    setTakeOver(false)
    changed()
  }
  const sent = (noted = false) => {
    setSends((n) => n + 1)
    if (noted) changed()
    else asked()
  }

  const privateOwner =
    !readOnly &&
    !unreadable &&
    !archived &&
    members.data?.base === base &&
    !('failed' in members.data) &&
    members.data.members.length === 0
  useModelBeingRead(model, !readOnly && beingRead(providers.data, model), providers.reload)
  const ownStart = meta.data !== undefined && (!meta.data.origin || meta.data.origin.kind === 'routine')
  const computersAnswer = privateOwner && ownStart
  const offered = useMemo(
    () => providers.data && (computersAnswer ? providers.data : withoutComputers(providers.data, model?.provider)),
    [providers.data, computersAnswer, model?.provider],
  )
  const agents = useMemo(
    () => agentChoices(offered ?? [], (provider, model) => cliModelName(t, provider, model)),
    [offered, t],
  )
  const family = useFamily(base, privateOwner, running, onChanged)
  const canDelegate = privateOwner && !cliName && meta.data?.origin?.kind !== 'child'
  const childAccounts = useChildAccounts(workspace, canDelegate)
  const last = messages.at(-1)
  const reply = messages.findLast((m) => m.role !== 'note')

  return (
    <SpeechScope workspace={workspace} conversation={id}>
      <section ref={chatElement} className="ui-chat" aria-label={t('conversations.conversation')}>
        <ConversationHead
          workspace={workspace}
          backHref={backHref}
          conversation={meta.data}
          hideAgent={hideAgent}
          failed={Boolean(meta.error) && !meta.data}
          url={base}
          onChanged={changed}
          buildHref={buildHref}
          browserEnabled={(Boolean(browser.data?.enabled) || computers) && !readOnly}
          browserOpen={browserOpen}
          onToggleBrowser={() => {
            setBrowserOpen(!browserOpen)
            setTakeOver(false)
            browser.reload()
          }}
          status={status}
          voiceOpen={voiceOpen}
          onToggleVoice={() => setVoiceOpen((open) => !open)}
          modelName={modelLabel(t, providers.data, model)}
        />
        <StreamState key={base} status={status} unreadable={unreadable} />
        <div className="ui-chat-notices">
          {help && !archived && !readOnly && (
            <HelpCard
              help={help}
              conversation={base}
              canTakeOver={Boolean(browser.data?.enabled)}
              where={where}
              takenOver={takeOver}
              onTakeOver={() => {
                setBrowserOpen(true)
                setTakeOver(true)
                browser.reload()
              }}
              onAnswered={() => {
                setTakeOver(false)
                onChanged()
              }}
            />
          )}
          {(people.length > 1 || mayDecide) && meta.data?.id === id && (
            <div className="ui-chat-presence">
              <span>{t('conversations.share.owner', { name: meta.data.owner.name })}</span>
              {status === 'live' && viewers.length > 0 && (
                <span>{t('conversations.share.viewing', { names: format.list(viewers.map((p) => p.name)) })}</span>
              )}
              {mayDecide && <div ref={setTraySlot} className="ui-chat-tray-slot" />}
            </div>
          )}
          <StateNotices unreadable={unreadable} backHref={backHref} />
          {meta.error && !unreadable && (
            <Notice
              tone="danger"
              action={
                !refused && (
                  <Button size="sm" onClick={meta.reload}>
                    {t('app.tryAgain')}
                  </Button>
                )
              }
            >
              {meta.error}
            </Notice>
          )}
          {maySuggest && meta.data && (
            <SuggestBox
              key={`suggest-${base}`}
              base={base}
              owner={meta.data.owner.name}
              list={suggestions}
              messages={messages}
              archived={archived}
              onGone={focusChat}
            />
          )}
          {meta.data?.id === id && readOnly && !unreadable && !refused && (
            <GuestNotice key={base} conversation={meta.data} base={base} backHref={backHref} onChanged={onChanged} />
          )}
          {meta.data?.id === id && !readOnly && meta.data.held_parts_pending && !unreadable && !refused && (
            <HeldPartsNotice
              key={base}
              base={base}
              onChanged={() => {
                meta.reload()
                onChanged()
              }}
            />
          )}
          {privateOwner && meta.data?.id === id && meta.data.owner_only && (
            <Notice>{t('conversations.share.ownerOnly')}</Notice>
          )}
          {modelFailed && (
            <Notice
              tone="danger"
              action={
                <Button size="sm" onClick={checkModelAgain}>
                  {t('app.tryAgain')}
                </Button>
              }
            >
              {t('conversations.model.readFailed')}
            </Notice>
          )}
          {noModel && (
            <ModelSetupNotice
              workspace={workspace}
              providers={providers.data}
              error={providers.error}
              onRetry={providers.reload}
              onCheckAgain={checkModelAgain}
            />
          )}
          {reconnect && !readOnly && !asking && (
            <ReconnectBanner workspace={workspace} account={reconnect} onConnected={cli.reload} />
          )}
          {browserOpen && !readOnly && (
            <BrowserPanel
              workspace={workspace}
              locating={locating}
              onLocating={setLocating}
              status={browser}
              interactive={takeOver}
              onInteractive={setTakeOver}
              onClose={() => {
                setBrowserOpen(false)
                setTakeOver(false)
              }}
            />
          )}
        </div>
        <VisuallyHidden>
          <span role="status">
            {running
              ? t('conversations.agentWorking')
              : last?.role === 'assistant' && !last.pending
                ? t('conversations.agentReplied')
                : ''}
          </span>
        </VisuallyHidden>
        {family.parent && <ParentBanner workspace={workspace} parent={family.parent} />}
        <ChatTranscript
          jobs={family.jobs}
          childAccounts={childAccounts.accounts}
          workspace={workspace}
          messages={messages}
          people={authors}
          peopleKnown={lastMembers.current.known}
          started={Boolean(view)}
          running={running}
          truncated={truncated}
          apps={apps}
          waiting={waiting}
          sends={sends}
          onLoadEarlier={older.loadEarlier}
          loadingEarlier={older.loading}
          earlierError={older.error}
          turns={turns}
          base={base}
          canRetry={!readOnly && meta.data?.role === 'owner' && !archived && !unreadable && !continuing}
          showToolInput={meta.data?.role === 'owner'}
          showProviderText={meta.data?.role === 'owner'}
          activity={preferences.data?.agent_activity ?? (preferences.loading ? 'hidden' : 'collapsed')}
          startNotes={
            meta.data?.id === id && !readOnly && <DefaultNotes notes={notesOf(meta.data)} workspace={workspace} />
          }
          onSent={asked}
          notice={notice}
          empty={
            <ConversationStart
              reader={meta.data?.role === 'viewer'}
              workspace={workspace}
              providers={providers.data}
              buildApps={Boolean(buildHref) && !readOnly}
              browse={Boolean(browser.data?.enabled) && !readOnly}
              attach={attachments.enabled && !readOnly && !archived}
            />
          }
          footer={
            !readOnly && reply?.failed && !running && !archived && !unreadable && model && lastEntry !== undefined ? (
              <>
                <ContinueBar
                  routine={meta.data?.origin?.kind === 'routine'}
                  key={lastEntry}
                  base={base}
                  current={model}
                  accounts={accounts}
                  reload={cli.reload}
                  afterEntry={lastEntry}
                  claim={claimModel}
                  onContinued={() => {
                    setTakeOver(false)
                    onChanged()
                  }}
                  onPending={setContinuing}
                />
                {meta.data?.role === 'owner' && cliName && !lastUserMessage?.plain && (
                  <NodeWaitOffer
                    key={`wait-${lastEntry}`}
                    workspace={workspace}
                    conversation={id}
                    entry={lastEntry}
                    content={lastUserMessage?.text ?? ''}
                  />
                )}
              </>
            ) : undefined
          }
        />
        <ChildStrip
          key={base}
          base={base}
          workspace={workspace}
          jobs={family.jobs}
          known={family.known}
          reload={family.reload}
          rows={rows}
          allowed={family.accounts}
          accounts={childAccounts.accounts}
        />
        {running && !archived && !unreadable && meta.data?.id === id && meta.data.role === 'owner' && (
          <KeyRequest key={base} base={base} user={meta.data.owner.id} />
        )}
        {(cliName || askable) && (
          <div className="ui-chat-ask">
            <CliQuestions url={base} cli={cliName ?? undefined} questions={questions} calls={waitingCalls} />
          </div>
        )}
        {mayDecide && (
          <SuggestionTray
            key={`suggest-${base}`}
            base={base}
            list={suggestions}
            people={lastMembers.current.people}
            archived={archived}
            ready={membersKnown}
            slot={traySlot}
            onSent={sent}
            onUnknown={reloadMembers}
            onGone={focusChat}
          />
        )}
        {(canPost || unavailableComposer) && (
          <Composer
            canDelegate={canDelegate}
            childAccounts={childAccounts.accounts}
            reloadChildAccounts={childAccounts.reload}
            workspace={workspace}
            base={base}
            archived={archived}
            archivedBy={meta.data && meta.data.role !== 'owner' ? meta.data.owner.name : undefined}
            archivedAction={meta.data?.role === 'owner' ? <Unarchive base={base} onDone={changed} /> : undefined}
            unreadable={unreadable}
            running={running}
            asking={asking}
            onSent={sent}
            onSendFailed={meta.reload}
            agents={readOnly ? [] : agents}
            people={people}
            sharingOwner={meta.data?.id === id && meta.data.role === 'owner' ? meta.data.owner.id : undefined}
            canNote={!readOnly}
            onSwitching={startRead}
            meter={
              model ? (
                <ContextMeter
                  base={base}
                  turns={turns}
                  engine={engineOfLastTurn(messages, running)}
                  window={contextWindowOf(providers.data, model)}
                />
              ) : undefined
            }
            attachments={attachments}
            voice={
              voiceOpen && !readOnly && !archived && !unreadable ? (
                <VoiceMode
                  key={base}
                  workspace={workspace}
                  base={base}
                  disabled={running || continuing}
                  onSent={asked}
                  permission={cliName ? questions.data?.requests[0]?.id : undefined}
                />
              ) : undefined
            }
          >
            {!hideAgent && !archived && <AgentPicker workspace={workspace} current={ownerAgent(meta.data)} />}
            {(personal || model?.account) && model && !archived && !unreadable && (
              <ConversationAccount
                key={base}
                base={base}
                accounts={accounts.filter((a) => a.cli === cliName)}
                reload={cli.reload}
                current={model}
                disabled={running || continuing}
                claim={claimModel}
              />
            )}
            {(!readOnly || unavailableComposer) && offered && (model || (noModel && hasChoices)) && (
              <ModelPicker
                workspace={workspace}
                url={`${base}/model`}
                providers={offered}
                current={model}
                claim={claimModel}
                disabled={archived || unreadable || continuing}
                keepAccount={accountUsable}
                ownLogins={meta.data?.role === 'owner'}
                onAccounts={cli.reload}
                onOpen={providers.reload}
              />
            )}
            {!readOnly && meta.data && !archived && !unreadable && effortSupported(providers.data, model) && (
              <EffortChip
                key={base}
                conversation={meta.data}
                url={base}
                disabled={continuing}
                onChanged={meta.reload}
              />
            )}
            {(cliName || (!readOnly && permissionShown)) && meta.data && !archived && !unreadable && (
              <CliPermissionsChip
                conversation={meta.data}
                url={base}
                cli={cliName}
                disabled={continuing}
                onChanged={meta.reload}
              />
            )}
          </Composer>
        )}
      </section>
    </SpeechScope>
  )
}
