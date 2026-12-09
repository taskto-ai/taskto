import { useId, useRef } from 'react'
import { ApiError, api, ws } from '../api'
import { agentChoices } from '../conversations/agentMention'
import { Composer } from '../conversations/Composer'
import type { ModelProvider } from '../conversations/ModelPicker'
import { sendMessage } from '../conversations/sendMessage'
import { createConversation } from '../conversations/startConversation'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { useMounted } from '../mounted'
import { routePath, useNavigate } from '../router'
import { SessionEnded, sameLogin } from '../session'
import { Heading } from '../ui/Heading'
import { draftKey, readDraftJson, writeDraft } from '../uiState'

type Pending = { conversation: number; content: string; requestId: string }

export function HomeComposer({ workspace }: { workspace: number }) {
  const t = useT()
  const go = useNavigate()
  const navigate = useRef(go)
  navigate.current = go
  const mounted = useMounted()
  const heading = useId()
  const base = `${ws(workspace)}/home`
  const pendingKey = draftKey('message', base, 'pending')
  const pending = useRef<Pending | null>(null)
  const sent = useRef<number | null>(null)
  const providers = useLoad(
    () => api<{ providers: ModelProvider[] }>(`${ws(workspace)}/models`).then((r) => r.providers),
    [workspace],
  )
  const agents = agentChoices(providers.data ?? [], (provider, model) =>
    t('conversations.model.cliOption', { provider, model }),
  )

  const sendFirstMessage = async (content: string, id: string) => {
    const same = sameLogin()
    const earlier = pending.current ?? readDraftJson<Pending>(pendingKey)
    const conversation = earlier?.conversation ?? (await createConversation(workspace)).id
    if (!same()) throw new SessionEnded()
    const requestId = earlier?.content === content ? earlier.requestId : id
    pending.current = { conversation, content, requestId }
    writeDraft(pendingKey, JSON.stringify(pending.current))
    try {
      const reply = await sendMessage(`${ws(workspace)}/conversations/${conversation}`, content, requestId)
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
      }
      throw err
    }
  }

  return (
    <section className="ui-home-composer" aria-labelledby={heading}>
      <Heading level={2} id={heading}>
        {t('home.startChat')}
      </Heading>
      <Composer
        workspace={workspace}
        base={base}
        agents={agents}
        canNote={false}
        sendFirstMessage={sendFirstMessage}
        onSent={() => {
          const id = sent.current
          pending.current = null
          writeDraft(pendingKey, null)
          if (mounted.current && id !== null) {
            navigate.current(routePath({ workspace, section: 'conversations', item: String(id) }))
          }
        }}
      />
    </section>
  )
}
