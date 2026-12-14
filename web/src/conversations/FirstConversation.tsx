import { api, BROWSER, type BrowserStatus, ws } from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { useStartExamples } from './ConversationStart'
import { FirstMessage } from './FirstMessage'

export function FirstConversation({
  workspace,
  phone,
  onStarted,
}: {
  workspace: number
  phone: boolean
  onStarted: (conversation: number) => void
}) {
  const t = useT()
  const browser = useLoad(() => api<BrowserStatus>(BROWSER), [])
  const examples = useStartExamples({ buildApps: true, browse: Boolean(browser.data?.enabled) })
  return (
    <FirstMessage
      workspace={workspace}
      base={`${ws(workspace)}/conversations/start`}
      className="ui-chat-first"
      heading={t('conversations.askAgent')}
      intro={<p className="ui-chat-first-intro">{t('conversations.intro')}</p>}
      suggestions={examples}
      setupHint
      autoFocus={!phone}
      onStarted={onStarted}
    />
  )
}
