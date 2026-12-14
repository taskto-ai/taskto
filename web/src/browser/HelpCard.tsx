import { useEffect, useId, useRef, useState } from 'react'
import { api, errorText } from '../api'
import { t as translate, useT } from '../i18n'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { Textarea } from '../ui/Textarea'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import './Browser.css'
import type { Where } from './computers'

export type HelpRequest = { reason: string; message: string }

const TITLE = {
  login: 'browser.help.login',
  captcha: 'browser.help.captcha',
  two_factor: 'browser.help.two_factor',
} as const

const sameWhere = (a: Where, b: Where) =>
  a !== null && b !== null && a.kind === b.kind && (a.kind === 'server' || (b.kind === 'computer' && a.id === b.id))

export const notNowMessage = () => translate('browser.help.notNowMessage')

export function HelpCard({
  help,
  conversation,
  canTakeOver,
  takenOver = false,
  onTakeOver,
  onAnswered,
  where: current = { kind: 'server' },
}: {
  help: HelpRequest
  conversation: string
  where?: Where
  canTakeOver: boolean
  takenOver?: boolean
  onTakeOver: () => void
  onAnswered: () => void
}) {
  const t = useT()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [replying, setReplying] = useState(false)
  const [reply, setReply] = useState('')
  const [origin, setOrigin] = useState<Where>(null)
  const done = useRef<HTMLButtonElement>(null)
  const ids = useId()
  const cancelled = useRef(false)
  useEffect(() => {
    if (!replying && cancelled.current) {
      cancelled.current = false
      done.current?.focus()
    }
  }, [replying])
  if (origin === null && current !== null) setOrigin(current)
  const where = sameWhere(origin, current) ? current : null
  const takeOverFirst = where?.kind === 'server' && canTakeOver && !takenOver
  const answer = async (content: string) => {
    setBusy(true)
    setError(null)
    try {
      const id = globalThis.crypto?.randomUUID?.() ?? `${Date.now()}-${Math.random().toString(36).slice(2)}`
      await api(`${conversation}/messages`, {
        method: 'POST',
        body: { content, request_id: id },
      })
      onAnswered()
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <section className="ui-browser-help" aria-label={t('browser.help.label')}>
      <Notice
        tone="info"
        title={t(Object.hasOwn(TITLE, help.reason) ? TITLE[help.reason as keyof typeof TITLE] : 'browser.help.other')}
      >
        <p className="ui-browser-help-said">{help.message}</p>
        <p className="ui-browser-note">
          {where?.kind === 'server'
            ? t('browser.help.waiting')
            : where
              ? t('browser.help.lookAt', {
                  name: where.name ?? t('browser.location.unknownComputer'),
                })
              : t('browser.help.lookWhere')}
        </p>
        <div className="ui-browser-actions">
          {where?.kind === 'server' && (
            <Button
              size="sm"
              icon="browser"
              variant={takeOverFirst ? 'primary' : 'secondary'}
              disabled={!canTakeOver}
              onClick={onTakeOver}
            >
              {t('browser.takeOver')}
            </Button>
          )}
          <Button
            ref={done}
            size="sm"
            variant={takeOverFirst ? 'secondary' : 'primary'}
            disabled={busy || replying}
            aria-describedby={`${ids}-done`}
            onClick={() => setReplying(true)}
          >
            {t('browser.help.done')}
          </Button>
          <Button
            size="sm"
            variant="ghost"
            disabled={busy}
            aria-describedby={`${ids}-notnow`}
            onClick={() => answer(notNowMessage())}
          >
            {t('browser.help.notNow')}
          </Button>
          <VisuallyHidden>
            <span id={`${ids}-done`}>{t('browser.help.doneHint')}</span>
            <span id={`${ids}-notnow`}>{t('browser.help.notNowHint')}</span>
          </VisuallyHidden>
        </div>
        {where?.kind === 'server' && !canTakeOver && <p className="ui-browser-note">{t('browser.help.unavailable')}</p>}
        {replying && (
          <div className="ui-browser-reply">
            <Field label={t('browser.help.replyLabel')} hint={t('browser.help.replyHint')}>
              <Textarea autoFocus value={reply} onChange={(event) => setReply(event.target.value)} disabled={busy} />
            </Field>
            <div className="ui-browser-actions">
              <Button size="sm" disabled={busy || !reply.trim()} onClick={() => answer(reply.trim())}>
                {t('browser.help.sendReply')}
              </Button>
              <Button
                size="sm"
                variant="ghost"
                disabled={busy}
                onClick={() => {
                  cancelled.current = true
                  setReplying(false)
                }}
              >
                {t('common.cancel')}
              </Button>
            </div>
          </div>
        )}
      </Notice>
      {error && <Notice tone="danger">{error}</Notice>}
    </section>
  )
}
