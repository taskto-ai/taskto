import { type ReactNode, type Ref, useCallback, useEffect, useId, useRef, useState } from 'react'
import { useMounted } from '../mounted'
import { Button } from '../ui/Button'
import { Heading } from '../ui/Heading'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Skeleton } from '../ui/Skeleton'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { type PanelT, usePanelT } from './i18n'

export const CODES = [
  'paired',
  'offer_changed',
  'account_unchecked',
  'phrase_missing',
  'link_invalid',
  'server_invalid',
  'code_invalid',
  'pairing_off',
  'reply_invalid',
  'client_failed',
  'not_saved',
  'window_failed',
  'picker_failed',
  'service_user',
  'service_protected',
  'service_unknown',
  'service_stopped',
  'work_running',
  'sudo_rules',
  'agent_changed',
  'agent_busy',
  'agent_missing',
  'agent_unread',
  'agent_failed',
  'agent_sign_in',
  'agent_cancelled',
  'agent_offers_none',
  'agent_unreachable',
  'model_program',
  'model_address',
  'model_key',
  'model_context',
  'unexpected_reply',
] as const

export function errorText(t: PanelT, error: unknown): string {
  const said = (error instanceof Error ? error.message : typeof error === 'string' ? error : '').trim()
  const code = CODES.find((word) => word === said)
  if (code) return t(`panel.errors.${code}`)
  return said && !/^[a-z]+(_[a-z]+)*$/.test(said) ? said : t('panel.errors.unknown')
}

export function useAct() {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const inflight = useRef(false)
  const mounted = useMounted()
  const run = useCallback(
    async (work: () => Promise<unknown>): Promise<boolean> => {
      if (inflight.current) return false
      inflight.current = true
      setBusy(true)
      setError(null)
      try {
        await work()
        return true
      } catch (e) {
        if (mounted.current) setError(e ?? new Error())
        return false
      } finally {
        inflight.current = false
        if (mounted.current) setBusy(false)
      }
    },
    [mounted],
  )
  const clear = useCallback(() => setError(null), [])
  return { busy, error, run, clear }
}

export function useReply<T>(ask: () => Promise<T>) {
  const [data, setData] = useState<T | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [loading, setLoading] = useState(true)
  const latest = useRef(0)
  const reload = useCallback(async () => {
    latest.current += 1
    const mine = latest.current
    setLoading(true)
    try {
      const reply = await ask()
      if (mine !== latest.current) return
      setData(reply)
      setError(null)
    } catch (e) {
      if (mine === latest.current) setError(e ?? new Error())
    }
    if (mine === latest.current) setLoading(false)
  }, [ask])
  useEffect(() => {
    reload()
    return () => {
      latest.current += 1
    }
  }, [reload])
  const put = useCallback((reply: T) => {
    latest.current += 1
    setData(reply)
    setLoading(false)
  }, [])
  return { data, error, loading, reload, put }
}

export function ActionError({ error, onClose }: { error: unknown; onClose?: () => void }) {
  const t = usePanelT()
  if (error === null) return null
  return (
    <Notice
      tone="danger"
      title={t('panel.actionFailed')}
      action={
        onClose && (
          <Button size="sm" onClick={onClose}>
            {t('ui.dismiss')}
          </Button>
        )
      }
    >
      <span className="desktop-panel-said">{errorText(t, error)}</span>
    </Notice>
  )
}

export function Loaded<T>({
  reply,
  rows = 2,
  children,
}: {
  reply: { data: T | null; error: unknown; loading: boolean; reload: () => void }
  rows?: number
  children: (data: T) => ReactNode
}) {
  const t = usePanelT()
  return (
    <>
      {reply.error !== null && (
        <Notice
          tone="danger"
          title={t('panel.loadFailed')}
          action={
            <Button size="sm" loading={reply.loading} onClick={reply.reload}>
              {t('panel.tryAgain')}
            </Button>
          }
        >
          <span className="desktop-panel-said">{errorText(t, reply.error)}</span>
        </Notice>
      )}
      {reply.data !== null && children(reply.data)}
      {reply.data === null && reply.error === null && (
        <Panel padded>
          <div className="desktop-panel-loading" role="status">
            <VisuallyHidden>{t('panel.state.loading')}</VisuallyHidden>
            {Array.from({ length: rows }, (_, i) => `row-${i}`).map((id) => (
              <Skeleton key={id} height="var(--space-5)" />
            ))}
          </div>
        </Panel>
      )}
    </>
  )
}

export function Section({
  title,
  help,
  actions,
  titleRef,
  children,
}: {
  title: string
  titleRef?: Ref<HTMLHeadingElement>
  help?: ReactNode
  actions?: ReactNode
  children: ReactNode
}) {
  const id = useId()
  return (
    <section className="desktop-panel-section" aria-labelledby={id}>
      <div className="desktop-panel-section-head">
        <Heading level={2} id={id} ref={titleRef} tabIndex={titleRef ? -1 : undefined}>
          {title}
        </Heading>
        {actions && <div className="desktop-panel-actions">{actions}</div>}
      </div>
      {help && <p className="desktop-panel-help">{help}</p>}
      {children}
    </section>
  )
}
