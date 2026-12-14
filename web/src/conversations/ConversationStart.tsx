import { useT } from '../i18n'
import { EmptyState } from '../ui/EmptyState'
import { AgentSetupHint } from './AgentSetupHint'
import type { ModelProvider } from './ModelPicker'
import { hasModelChoices } from './modelReadiness'

export type StartCapabilities = {
  reader: boolean
  workspace: number
  providers: ModelProvider[] | undefined
  buildApps: boolean
  browse: boolean
  attach: boolean
}

export function ConversationStart({ reader, workspace, providers, buildApps, browse, attach }: StartCapabilities) {
  const t = useT()
  if (reader) return <EmptyState title={t('conversations.start.reader')} />
  if (providers && !hasModelChoices(providers)) {
    return (
      <EmptyState title={t('conversations.start.noModel')}>
        <AgentSetupHint workspace={workspace} providers={providers} />
      </EmptyState>
    )
  }
  const examples = [
    t('conversations.start.findDocs'),
    t('conversations.start.addCard'),
    ...(buildApps ? [t('conversations.start.buildApp')] : []),
    ...(browse ? [t('conversations.start.browse')] : []),
  ]
  return (
    <EmptyState title={t('conversations.start.title')}>
      <ul className="ui-chat-start-examples" aria-label={t('conversations.start.examples')}>
        {examples.map((example) => (
          <li key={example}>{example}</li>
        ))}
      </ul>
      <p>{attach ? t('conversations.start.tipsAttach') : t('conversations.start.tips')}</p>
    </EmptyState>
  )
}
