import { useId, useRef, useState } from 'react'
import { ApiError, api, type ModelRef, ws } from '../api'
import { agentChoices } from '../conversations/agentMention'
import { Composer } from '../conversations/Composer'
import { ModelPicker, type ModelProvider } from '../conversations/ModelPicker'
import { sendMessage } from '../conversations/sendMessage'
import { createConversation } from '../conversations/startConversation'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { useMounted } from '../mounted'
import { Link, routePath, useNavigate } from '../router'
import { SessionEnded, sameLogin } from '../session'
import { Button } from '../ui/Button'
import { Heading } from '../ui/Heading'
import { Notice } from '../ui/Notice'
import { draftKey, readDraftJson, writeDraft } from '../uiState'

type Pending = { conversation: number; content: string; requestId: string }
type NeedsModel = { conversation: number; chosen?: ModelRef }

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
  const [needsModel, setNeedsModel] = useState<NeedsModel | null>(null)
  const providers = useLoad(
    () => api<{ providers: ModelProvider[] }>(`${ws(workspace)}/models`).then((r) => r.providers),
    [workspace],
  )
  const agents = agentChoices(providers.data ?? [], (provider, model) =>
    t('conversations.model.cliOption', { provider, model }),
  )
  const hasChoices = Boolean(providers.data?.some((p) => p.models.length > 0))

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
        setNeedsModel(null)
      }
      if (same() && err instanceof ApiError && err.code === 'conversation_no_model' && mounted.current) {
        setNeedsModel((now) => (now?.conversation === conversation ? now : { conversation }))
      }
      throw err
    }
  }

  const recheck = () => providers.reload()
  const claim = () => (chosen: ModelRef) =>
    setNeedsModel((now) => (now && pending.current?.conversation === now.conversation ? { ...now, chosen } : now))

  return (
    <section className="ui-home-composer" aria-labelledby={heading}>
      <Heading level={2} id={heading}>
        {t('home.startChat')}
      </Heading>
      {needsModel && providers.error && !providers.data && (
        <Notice
          tone="danger"
          action={
            <Button size="sm" onClick={recheck}>
              {t('app.tryAgain')}
            </Button>
          }
        >
          {providers.error}
        </Notice>
      )}
      {needsModel && providers.data && !hasChoices && (
        <Notice
          tone="warning"
          action={
            <Button size="sm" onClick={recheck}>
              {t('conversations.model.checkAgain')}
            </Button>
          }
        >
          {t.rich('conversations.model.noneSetup', {
            link: (text) => (
              <Link key="providers" href={routePath({ workspace, section: 'settings', item: 'providers' })}>
                {text}
              </Link>
            ),
          })}
        </Notice>
      )}
      {needsModel && providers.data && hasChoices && <Notice>{t('conversations.model.chooseNotice')}</Notice>}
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
          setNeedsModel(null)
          if (mounted.current && id !== null) {
            navigate.current(routePath({ workspace, section: 'conversations', item: String(id) }))
          }
        }}
      >
        {needsModel && providers.data && hasChoices && (
          <ModelPicker
            workspace={workspace}
            url={`${ws(workspace)}/conversations/${needsModel.conversation}/model`}
            providers={providers.data}
            current={needsModel.chosen}
            cli={undefined}
            claim={claim}
            disabled={false}
            onOpen={providers.reload}
          />
        )}
      </Composer>
    </section>
  )
}
