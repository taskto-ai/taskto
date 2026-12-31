import { useEffect, useRef, useState } from 'react'
import { errorText } from '../api'
import { useFormat, useT } from '../i18n'
import { sameSession } from '../session'
import { Button } from '../ui/Button'
import { IconButton } from '../ui/IconButton'
import { Notice } from '../ui/Notice'
import { SpeakTurn } from './SpeakTurn'
import { requestId, sendMessage } from './sendMessage'
import { HELD_TURN, type TurnGroup } from './turnGroups'

export function TurnFooter({
  group,
  base,
  canRetry,
  onSent,
}: {
  group: TurnGroup
  base: string
  canRetry: boolean
  onSent: () => void
}) {
  const t = useT()
  const f = useFormat()
  const waiting = group.turn === undefined && group.last && !group.reply.copied
  const turn = group.turn ?? (waiting ? HELD_TURN : undefined)
  const at = turn?.ended_at ?? turn?.started_at
  const counted = turn !== undefined && turn.input_tokens + turn.output_tokens > 0
  const retryable =
    canRetry && !group.user?.copied && group.last && !group.reply.failed && Boolean(group.user?.text.trim())
  return (
    <div className="ui-chat-footer">
      <div className="ui-chat-footer-actions">
        {group.markdown && <CopyReply markdown={group.markdown} />}
        {group.speakable.length > 0 && <SpeakTurn keys={group.speakable.map((m) => m.key)} />}
        {retryable && group.user && (
          <Retry
            base={base}
            text={group.user.text}
            plain={group.user.plain === true}
            stopped={group.reply.stopped === true}
            onSent={onSent}
          />
        )}
      </div>
      {turn && (
        <p className="ui-chat-footer-facts" data-waiting={waiting || undefined} aria-hidden={waiting || undefined}>
          {at && <time dateTime={at}>{f.time(at)}</time>}
          {turn.duration_ms !== undefined && <span>{f.duration(turn.duration_ms)}</span>}
          {counted && (
            <>
              <span className="ui-chat-footer-tokens">
                {t('conversations.footer.inputTokens', { count: f.number(turn.input_tokens, { notation: 'compact' }) })}
              </span>
              <span className="ui-chat-footer-tokens">
                {t('conversations.footer.outputTokens', {
                  count: f.number(turn.output_tokens, { notation: 'compact' }),
                })}
              </span>
            </>
          )}
        </p>
      )}
    </div>
  )
}

function CopyReply({ markdown }: { markdown: string }) {
  const t = useT()
  const [copied, setCopied] = useState(false)
  useEffect(() => {
    if (!copied) return
    const timer = setTimeout(() => setCopied(false), 2000)
    return () => clearTimeout(timer)
  }, [copied])
  return (
    <IconButton
      size="sm"
      icon={copied ? 'check' : 'copy'}
      label={copied ? t('common.copied') : t('conversations.footer.copy')}
      onClick={() => {
        const same = sameSession()
        navigator.clipboard.writeText(markdown).then(
          () => {
            if (same()) setCopied(true)
          },
          () => {},
        )
      }}
    />
  )
}

function Retry({
  base,
  text,
  plain,
  stopped,
  onSent,
}: {
  base: string
  text: string
  plain: boolean
  stopped: boolean
  onSent: () => void
}) {
  const t = useT()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const pending = useRef<string | null>(null)
  const retry = async () => {
    pending.current ??= requestId()
    setBusy(true)
    setError(null)
    const same = sameSession()
    try {
      await sendMessage(base, text, pending.current, { plain })
      pending.current = null
      if (same()) onSent()
    } catch (e) {
      if (same()) setError(errorText(e))
      else pending.current = null
    } finally {
      setBusy(false)
    }
  }
  return (
    <>
      <Button size="sm" variant="ghost" disabled={busy} onClick={retry}>
        {t(stopped ? 'conversations.footer.retry' : 'conversations.footer.answerAgain')}
      </Button>
      {error && <Notice tone="danger">{error}</Notice>}
    </>
  )
}
