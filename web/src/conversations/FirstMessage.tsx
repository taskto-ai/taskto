import { type ReactNode, useId, useRef, useState } from 'react'
import { ApiError, api, type ModelRef, ws } from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { useMounted } from '../mounted'
import { routePath, useNavigate } from '../router'
import { SessionEnded, sameLogin } from '../session'
import { FirstUseNotice } from '../settings/AgentActivityNotice'
import { Button } from '../ui/Button'
import { Heading } from '../ui/Heading'
import { draftKey, readDraftJson, writeDraft } from '../uiState'
import { FirstAccount } from './AccountPicker'
import { AgentPicker, useDraftAgent } from './AgentPicker'
import { AgentSetupHint } from './AgentSetupHint'
import { agentChoices } from './agentMention'
import type { FileRef } from './attachmentFiles'
import { Composer } from './Composer'
import { hasModelChoices, ModelPicker, type ModelProvider } from './ModelPicker'
import { ModelSetupNotice } from './ModelSetupNotice'
import { hasReadyModel } from './modelReadiness'
import { sendMessage } from './sendMessage'
import { createConversation } from './startConversation'

type Pending = { delegate?: boolean; conversation: number; content: string; requestId: string; files?: string }
type NeedsModel = { conversation: number; chosen?: ModelRef }

export function FirstMessage({
  workspace,
  base,
  className,
  heading,
  intro,
  suggestions = [],
  setupHint = false,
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
  setupHint?: boolean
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
  const agent = useDraftAgent(workspace, local ? null : base)
  const retry = pending.current ?? readDraftJson<Pending>(pendingKey)
  const sent = useRef<number | null>(null)
  const [needsModel, setNeedsModel] = useState<NeedsModel | null>(null)
  const [fill, setFill] = useState<{ text: string; n: number } | undefined>()
  const providers = useLoad(
    () => api<{ providers: ModelProvider[] }>(`${ws(workspace)}/models`).then((r) => r.providers),
    [workspace],
  )
  const agents = agentChoices(providers.data ?? [], (provider, model) =>
    t('conversations.model.cliOption', { provider, model }),
  )
  const [account, setAccount] = useState<ModelRef>()
  const [creating, setCreating] = useState(false)
  const hasChoices = hasModelChoices(providers.data)

  const sendFirstMessage = async (content: string, id: string, delegate = false) => {
    const same = sameLogin()
    const earlier = pending.current ?? readDraftJson<Pending>(pendingKey)
    const agentId = earlier ? undefined : agent.id()
    setCreating(true)
    try {
      const refs = local ? await local.upload() : undefined
      const files = refs && JSON.stringify(refs)
      local?.check()
      const conversation =
        earlier?.conversation ??
        (
          await createConversation(workspace, account, local?.headers, agentId).catch((error: unknown) => {
            if (same() && mounted.current && agentId && error instanceof ApiError && error.status === 404)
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
        const reply = await sendMessage(
          `${ws(workspace)}/conversations/${conversation}`,
          content,
          requestId,
          undefined,
          refs,
          local?.headers,
          delegate,
        )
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

  const recheck = () => providers.reload()
  const claim = () => (chosen: ModelRef) =>
    setNeedsModel((now) => (now && pending.current?.conversation === now.conversation ? { ...now, chosen } : now))

  const suggest = (text: string) => setFill((now) => ({ text, n: (now?.n ?? 0) + 1 }))
  const start = (
    <section className={className} aria-labelledby={headingId}>
      <Heading level={2} id={headingId}>
        {heading}
      </Heading>
      {intro}
      <FirstUseNotice workspace={workspace} />
      {setupHint && !needsModel && providers.data && (
        <AgentSetupHint workspace={workspace} providers={providers.data} />
      )}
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
            : agent.waiting || agent.stale
              ? null
              : { agent: agent.agent?.id }
        }
        canNote={false}
        canDelegate={Boolean(onStarted)}
        restoreDelegate={Boolean(retry?.delegate)}
        autoFocus={autoFocus}
        fill={fill}
        sendFirstMessage={sendFirstMessage}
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
            current={account}
            onChange={(m) => setAccount(m.account ? m : undefined)}
            disabled={creating || !!pending.current}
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
            onOpen={providers.reload}
          />
        )}
      </Composer>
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
