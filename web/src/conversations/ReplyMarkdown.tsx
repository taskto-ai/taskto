import { type ReactNode, useMemo, useState } from 'react'
import { type Key, useT } from '../i18n'
import { type AlertKind, type CodeFence, type Drawings, type LinkHandler, Markdown } from '../markdown'
import { replyParser } from '../svg/rawSvg'
import { rootOf } from '../svg/svgText'
import { CodeBlock } from '../ui/CodeBlock'
import { Notice, type NoticeTone } from '../ui/Notice'
import { ScrollRegion } from '../ui/ScrollRegion'
import { Drawing } from './Drawing'
import { ReplyView } from './ReplyView'
import { isViewFence, mayBecomeAView } from './readReplyView'
import { StaticPage } from './StaticPage'
import '../knowledge/prose.css'
import './ReplyMarkdown.css'

const ALERTS: Record<AlertKind, { tone: NoticeTone; title: Key }> = {
  note: { tone: 'neutral', title: 'conversations.reply.note' },
  tip: { tone: 'success', title: 'conversations.reply.tip' },
  important: { tone: 'info', title: 'conversations.reply.important' },
  warning: { tone: 'warning', title: 'conversations.reply.warning' },
  caution: { tone: 'danger', title: 'conversations.reply.caution' },
}

const MAY_BECOME_A_DRAWING = /^(?:s|sv|svg|x|xm|xml)?$/i

function isDrawing(fence: CodeFence): boolean | 'unknown' {
  const lang = fence.lang?.toLowerCase()
  if (lang === 'svg') return true
  if (lang !== 'xml') return false
  const { root } = rootOf(fence.text)
  return root === 'unknown' ? 'unknown' : root === 'svg'
}

function drawCode(fence: CodeFence, streaming: boolean): ReactNode {
  const writing = streaming && fence.closed === false
  if (writing && fence.text === '' && (MAY_BECOME_A_DRAWING.test(fence.lang ?? '') || mayBecomeAView(fence.lang)))
    return null
  if (isViewFence(fence.lang))
    return <ReplyView source={fence.text} state={writing ? 'writing' : fence.closed ? 'closed' : 'cut'} />
  const drawing = isDrawing(fence)
  if (writing && drawing === 'unknown') return null
  const cut = !streaming && fence.closed === false
  if (drawing === true) return <Drawing source={fence.text} lang={fence.lang ?? 'svg'} finished={!writing} cut={cut} />
  if (fence.lang?.toLowerCase() === 'html')
    return <StaticPage source={fence.text} closed={fence.closed === true} settled={!writing} />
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
  const [parser] = useState(replyParser)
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
      parse: (written) => parser.parse(written, streaming),
    }),
    [streaming, t, parser],
  )
  return (
    <div className="ui-chat-markdown">
      <Markdown text={text} headingShift={2} lineBreaks onLink={onLink} look="document" drawings={drawings} />
    </div>
  )
}
