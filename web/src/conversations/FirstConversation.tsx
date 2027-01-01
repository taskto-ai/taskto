import { useRef } from 'react'
import { api, BROWSER, type BrowserStatus } from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { draftKey, readDraftJson } from '../uiState'
import { firstBase } from './agentDraft'
import { useStartExamples } from './ConversationStart'
import { FirstMessage } from './FirstMessage'

export function hasUnsentFirstMessage(workspace: number): boolean {
  return readDraftJson(draftKey('message', firstBase(workspace), 'pending')) !== null
}

export function FirstConversation({
  workspace,
  autoFocus,
  onStarted,
  draft,
}: {
  workspace: number
  draft?: string
  autoFocus: boolean
  onStarted: (conversation: number) => void
}) {
  const t = useT()
  const focusOnMount = useRef(autoFocus)
  const browser = useLoad(() => api<BrowserStatus>(BROWSER), [])
  const examples = useStartExamples({ buildApps: true, browse: Boolean(browser.data?.enabled) })
  return (
    <FirstMessage
      workspace={workspace}
      base={firstBase(workspace, draft)}
      className="ui-chat-first"
      heading={t('conversations.askAgent')}
      intro={<p className="ui-chat-first-intro">{t('conversations.intro')}</p>}
      suggestions={examples}
      setupHint="above"
      autoFocus={focusOnMount.current}
      onStarted={onStarted}
    />
  )
}
