import { useRef } from 'react'
import { api, BROWSER, type BrowserStatus, ws } from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { draftKey, readDraftJson } from '../uiState'
import { useStartExamples } from './ConversationStart'
import { FirstMessage } from './FirstMessage'

const firstBase = (workspace: number) => `${ws(workspace)}/conversations/start`

export function hasUnsentFirstMessage(workspace: number): boolean {
  return readDraftJson(draftKey('message', firstBase(workspace), 'pending')) !== null
}

export function FirstConversation({
  workspace,
  compact,
  onStarted,
}: {
  workspace: number
  compact: boolean
  onStarted: (conversation: number) => void
}) {
  const t = useT()
  const autoFocus = useRef(!compact)
  const browser = useLoad(() => api<BrowserStatus>(BROWSER), [])
  const examples = useStartExamples({ buildApps: true, browse: Boolean(browser.data?.enabled) })
  return (
    <FirstMessage
      workspace={workspace}
      base={firstBase(workspace)}
      className="ui-chat-first"
      heading={t('conversations.askAgent')}
      intro={<p className="ui-chat-first-intro">{t('conversations.intro')}</p>}
      suggestions={examples}
      setupHint
      autoFocus={autoFocus.current}
      onStarted={onStarted}
    />
  )
}
