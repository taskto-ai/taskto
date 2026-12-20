import { useEffect, useState } from 'react'
import type { CliQuestion } from '../api'
import { useFormat, useT } from '../i18n'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'

const CLASSES = ['write', 'destructive', 'external', 'browser', 'computer'] as const
const TICK_MS = 15_000

function useNow() {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), TICK_MS)
    return () => window.clearInterval(timer)
  }, [])
  return now
}

export function ToolApprovalCard({
  question,
  busy,
  onAnswer,
}: {
  question: CliQuestion
  busy: { id: string; allow: boolean } | null
  onAnswer: (q: CliQuestion, allow: boolean) => void
}) {
  const t = useT()
  const f = useFormat()
  const now = useNow()
  const left = question.expires_at ? Date.parse(question.expires_at) - now : Number.POSITIVE_INFINITY
  const kind = CLASSES.find((c) => c === question.class)
  const mine = busy?.id === question.id
  if (left <= 0) {
    return (
      <section className="ui-chat-question" aria-label={t('conversations.approval.label', { tool: question.tool })}>
        <Notice tone="info">{t('conversations.approval.expired')}</Notice>
      </section>
    )
  }
  return (
    <section className="ui-chat-question" aria-label={t('conversations.approval.label', { tool: question.tool })}>
      <Notice tone="warning" title={t('conversations.approval.title', { tool: question.tool })}>
        <p>
          {kind
            ? t('conversations.approval.setByAdmin', { class: t(`conversations.approval.class.${kind}`) })
            : t('conversations.approval.setByAdminAny')}
        </p>
        {question.input != null && (
          <pre className="ui-chat-output" dir="ltr">
            {question.input}
          </pre>
        )}
        {Number.isFinite(left) && <p>{t('conversations.approval.timeLeft', { time: f.duration(left) })}</p>}
        <span className="ui-chat-question-actions">
          <Button
            size="sm"
            variant="primary"
            loading={mine && busy.allow}
            disabled={mine && !busy.allow}
            onClick={() => onAnswer(question, true)}
          >
            {t('conversations.approval.allow')}
          </Button>
          <Button
            size="sm"
            loading={mine && !busy.allow}
            disabled={mine && busy.allow}
            onClick={() => onAnswer(question, false)}
          >
            {t('conversations.approval.deny')}
          </Button>
        </span>
      </Notice>
    </section>
  )
}
