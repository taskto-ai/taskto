import { useT } from '../i18n'
import { EmptyState } from '../ui/EmptyState'
import { PaperPlane } from '../ui/PaperPlane'
import { AgentSetupHint } from './AgentSetupHint'
import type { ModelProvider } from './ModelPicker'
import { hasModelChoices } from './modelReadiness'

export type StartCapabilities = {
  reader: boolean
  workspace: number
  providers: ModelProvider[] | undefined
  policy?: boolean
  buildApps: boolean
  browse: boolean
  attach: boolean
}

export function useStartExamples({ buildApps, browse }: { buildApps: boolean; browse: boolean }): string[] {
  const t = useT()
  return [
    t('conversations.start.findDocs'),
    t('conversations.start.addCard'),
    ...(buildApps ? [t('conversations.start.buildApp')] : []),
    ...(browse ? [t('conversations.start.browse')] : []),
  ]
}

export function ConversationStart({
  reader,
  workspace,
  providers,
  policy,
  buildApps,
  browse,
  attach,
}: StartCapabilities) {
  const t = useT()
  const examples = useStartExamples({ buildApps, browse })
  if (reader) return <EmptyState title={t('conversations.start.reader')} />
  if (providers && !hasModelChoices(providers)) {
    return (
      <EmptyState title={t(policy ? 'conversations.start.policyNone' : 'conversations.start.noModel')}>
        <AgentSetupHint workspace={workspace} providers={providers} policy={policy} />
      </EmptyState>
    )
  }
  return (
    <EmptyState icon={<PaperPlane landing />} title={t('conversations.start.title')}>
      <ul className="ui-chat-start-examples" aria-label={t('conversations.start.examples')}>
        {examples.map((example) => (
          <li key={example}>{example}</li>
        ))}
      </ul>
      <p>{attach ? t('conversations.start.tipsAttach') : t('conversations.start.tips')}</p>
    </EmptyState>
  )
}
