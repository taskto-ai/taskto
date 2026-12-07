import { useEffect, useRef, useState } from 'react'
import { errorText } from '../api'
import { useFormat, useT } from '../i18n'
import { sameSession } from '../session'
import { Button } from '../ui/Button'
import { IconButton } from '../ui/IconButton'
import { Notice } from '../ui/Notice'
import { Tooltip } from '../ui/Tooltip'
import { SpeakTurn } from './SpeakTurn'
import { requestId, sendMessage } from './sendMessage'
import type { TurnGroup } from './turnGroups'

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
  const turn = group.turn
  const at = turn?.ended_at ?? turn?.started_at
  const retryable = canRetry && group.last && !group.reply.failed && Boolean(group.user?.text.trim())
  return (
    <div className="ui-chat-footer">
      {turn && (
        <p className="ui-chat-footer-facts">
          {at && <time dateTime={at}>{f.time(at)}</time>}
          {turn.duration_ms !== undefined && <span>{f.duration(turn.duration_ms)}</span>}
          <Tooltip
            content={t('conversations.footer.cache', {
              read: f.number(turn.cache_read_tokens),
              write: f.number(turn.cache_write_tokens),
            })}
          >
            <Button size="sm" variant="ghost" className="ui-chat-footer-tokens">
              {t('conversations.footer.tokens', {
                input: f.number(turn.input_tokens, { notation: 'compact' }),
                output: f.number(turn.output_tokens, { notation: 'compact' }),
              })}
            </Button>
          </Tooltip>
        </p>
      )}
      <div className="ui-chat-footer-actions">
        {group.markdown && <CopyReply markdown={group.markdown} />}
        {group.speakable.length > 0 && <SpeakTurn keys={group.speakable.map((m) => m.key)} />}
        {retryable && group.user && <Retry base={base} text={group.user.text} onSent={onSent} />}
      </div>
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

function Retry({ base, text, onSent }: { base: string; text: string; onSent: () => void }) {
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
      await sendMessage(base, text, pending.current)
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
        {t('conversations.footer.retry')}
      </Button>
      {error && <Notice tone="danger">{error}</Notice>}
    </>
  )
}
