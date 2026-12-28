import { type ReactNode, useMemo } from 'react'
import { type Key, useT } from '../i18n'
import { type AlertKind, type CodeFence, type Drawings, type LinkHandler, Markdown } from '../markdown'
import { CodeBlock } from '../ui/CodeBlock'
import { Notice, type NoticeTone } from '../ui/Notice'
import { ScrollRegion } from '../ui/ScrollRegion'
import '../knowledge/prose.css'
import './ReplyMarkdown.css'

const ALERTS: Record<AlertKind, { tone: NoticeTone; title: Key }> = {
  note: { tone: 'neutral', title: 'conversations.reply.note' },
  tip: { tone: 'success', title: 'conversations.reply.tip' },
  important: { tone: 'info', title: 'conversations.reply.important' },
  warning: { tone: 'warning', title: 'conversations.reply.warning' },
  caution: { tone: 'danger', title: 'conversations.reply.caution' },
}

function drawCode(fence: CodeFence, streaming: boolean): ReactNode {
  return <CodeBlock code={fence.text} lang={fence.lang} settled={!streaming || fence.closed !== false} />
}

export function ReplyMarkdown({
  text,
  streaming = false,
  onLink,
}: {
  text: string
  streaming?: boolean
  onLink?: LinkHandler
}) {
  const t = useT()
  const drawings = useMemo<Drawings>(
    () => ({
      code: (fence) => drawCode(fence, streaming),
      alert: (kind, children) => (
        <Notice tone={ALERTS[kind].tone} title={t(ALERTS[kind].title)} live={false}>
          <div className="ui-chat-alert">{children}</div>
        </Notice>
      ),
      table: (table) => (
        <ScrollRegion className="ui-prose-table" label={t('conversations.reply.table')}>
          {table}
        </ScrollRegion>
      ),
    }),
    [streaming, t],
  )
  return (
    <div className="ui-chat-markdown">
      <Markdown text={text} headingShift={2} lineBreaks onLink={onLink} look="document" drawings={drawings} />
    </div>
  )
}
