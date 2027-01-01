import { type ReactNode, useEffect, useState } from 'react'
import type { CliQuestion } from '../api'
import { type T, useFormat, useT } from '../i18n'
import { Button } from '../ui/Button'
import { Disclosure } from '../ui/Disclosure'
import { Notice } from '../ui/Notice'
import { wholeRequest } from './approvalCall'
import type { ToolUse } from './transcript'

const CLASSES = ['write', 'destructive', 'external', 'browser', 'computer'] as const
const TICK_MS = 15_000

export type AskingChild = { title: string; head: ReactNode }

export function controlOf(t: T, child?: AskingChild) {
  return (control: string) =>
    child === undefined ? undefined : t('conversations.children.controlOf', { control, title: child.title })
}

function useNow() {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), TICK_MS)
    return () => window.clearInterval(timer)
  }, [])
  return now
}

function CutRequest({ question, calls, child }: { question: CliQuestion; calls: ToolUse[]; child?: AskingChild }) {
  const t = useT()
  const [whole, setWhole] = useState<string | null>(null)
  useEffect(() => {
    let current = true
    wholeRequest(question, calls).then(
      (text) => current && setWhole(text),
      () => current && setWhole(null),
    )
    return () => {
      current = false
    }
  }, [question, calls])
  return (
    <>
      <p>
        <strong>{t('conversations.approval.cut')}</strong>{' '}
        {whole === null ? t('conversations.approval.cutElsewhere') : t('conversations.approval.cutHere')}
      </p>
      {whole !== null && (
        <Disclosure
          look="text"
          opensByItself
          label={controlOf(t, child)(t('conversations.approval.whole'))}
          summary={t('conversations.approval.whole')}
        >
          <pre className="ui-chat-output" dir="ltr">
            {whole}
          </pre>
        </Disclosure>
      )}
    </>
  )
}

export function ToolApprovalCard({
  question,
  calls,
  busy,
  child,
  onAnswer,
}: {
  question: CliQuestion
  calls: ToolUse[]
  busy: { id: string; allow: boolean } | null
  child?: AskingChild
  onAnswer: (q: CliQuestion, allow: boolean) => void
}) {
  const t = useT()
  const f = useFormat()
  const now = useNow()
  const named = controlOf(t, child)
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
        {child?.head}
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
        {question.input_cut && <CutRequest question={question} calls={calls} child={child} />}
        {Number.isFinite(left) && <p>{t('conversations.approval.timeLeft', { time: f.duration(left) })}</p>}
        <span className="ui-chat-question-actions">
          <Button
            size="sm"
            variant="primary"
            aria-label={named(t('conversations.approval.allow'))}
            loading={mine && busy.allow}
            disabled={mine && !busy.allow}
            onClick={() => onAnswer(question, true)}
          >
            {t('conversations.approval.allow')}
          </Button>
          <Button
            size="sm"
            aria-label={named(t('conversations.approval.deny'))}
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
