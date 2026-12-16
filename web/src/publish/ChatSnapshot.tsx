import type { PublishChatMessage } from '../api.gen'
import { useT } from '../i18n'
import './publish.css'

export function ChatSnapshot({ messages }: { messages: PublishChatMessage[] }) {
  const t = useT()
  const rows = []
  for (const [position, message] of messages.entries()) {
    rows.push(
      <li key={position}>
        <strong>{t(message.role === 'user' ? 'publish.chat.request' : 'publish.chat.answer')}</strong>
        <p dir="auto">{message.text}</p>
      </li>,
    )
  }
  return <ol className="pub-chat">{rows}</ol>
}
