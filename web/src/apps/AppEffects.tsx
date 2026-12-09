import { useCallback, useEffect, useRef, useState } from 'react'
import {
  type AppDefinition,
  type AppEffect,
  type AppEffectList,
  type RecordHistory,
  api,
  codeText,
  errorText,
} from '../api'
import { type Format, has, type Key, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { boardItem, documentItem, Link, routePath } from '../router'
import { Badge, type BadgeTone } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Checkbox } from '../ui/Checkbox'
import { Notice } from '../ui/Notice'
import { Row, Rows } from '../ui/Rows'
import { shown } from './RecordParts'
import './AppEffects.css'

const POLL_MS = 3000
const PAGE = 50
const MAX_PAGE = 200

export function AppEffects({
  workspace,
  base,
  writable,
  reloadKey = 0,
  allowAgentRetry,
  definition,
}: {
  workspace: number
  definition?: AppDefinition
  base: string
  writable: boolean
  reloadKey?: number
  allowAgentRetry?: (force: boolean) => Promise<boolean>
}) {
  const [open, setOpen] = useState(false)
  const [failedOnly, setFailedOnly] = useState(false)
  const [older, setOlder] = useState<{ effects: AppEffect[]; more: boolean } | null>(null)
  const [olderError, setOlderError] = useState<string | null>(null)
  const [loadingOlder, setLoadingOlder] = useState(false)
  const t = useT()
  const query = failedOnly ? 'status=failed&' : ''
  const list = useLoad(() => api<AppEffectList>(`${base}/effects?${query}limit=${PAGE}`), [base, query, reloadKey])
  const pages = `${base}?${query}`
  const [olderPages, setOlderPages] = useState(pages)
  if (olderPages !== pages) {
    setOlderPages(pages)
    setOlder(null)
  }
  const olderRef = useRef(older)
  olderRef.current = older
  const refreshOlder = useCallback(async () => {
    const kept = olderRef.current
    const first = kept?.effects[0]
    if (!kept || !first) return
    const limit = Math.min(Math.max(kept.effects.length, PAGE), MAX_PAGE)
    try {
      const page = await api<AppEffectList>(`${base}/effects?${query}limit=${limit}&before=${first.id + 1}`)
      setOlder({ effects: page.effects, more: page.more ?? false })
    } catch (err) {
      setOlderError(errorText(err))
    }
  }, [base, query])
  const waiting = (list.data?.active ?? 0) > 0
  const { reload } = list
  const changed = useCallback(() => {
    reload()
    refreshOlder()
  }, [reload, refreshOlder])
  useEffect(() => {
    if (!waiting) return
    const timer = setInterval(changed, POLL_MS)
    return () => clearInterval(timer)
  }, [waiting, changed])

  const data = list.data
  if (!data || (data.effects.length === 0 && data.active === 0 && data.failed === 0 && !failedOnly)) return null
  const shown = [...data.effects, ...(older?.effects ?? [])]
  const more = older ? older.more : (data.more ?? false)
  const showOlder = async () => {
    const last = shown[shown.length - 1]
    if (!last) return
    setLoadingOlder(true)
    setOlderError(null)
    try {
      const page = await api<AppEffectList>(`${base}/effects?${query}limit=${PAGE}&before=${last.id}`)
      setOlder({ effects: [...(older?.effects ?? []), ...page.effects], more: page.more ?? false })
    } catch (err) {
      setOlderError(errorText(err))
    }
    setLoadingOlder(false)
  }
  const summary =
    data.active === 0
      ? t('apps.effects.failedCount', { count: data.failed })
      : data.failed === 0
        ? t('apps.effects.waitingCount', { count: data.active })
        : t('apps.effects.summary', { active: data.active, failed: data.failed })
  return (
    <section className="ui-effects" aria-label={t('apps.effects.open')}>
      <div className="ui-effects-head">
        <Button
          size="sm"
          variant="ghost"
          icon={open ? 'chevron-up' : 'chevron-down'}
          aria-expanded={open}
          aria-controls="ui-effects-panel"
          onClick={() => setOpen((o) => !o)}
        >
          {open ? t('apps.effects.close') : t('apps.effects.open')}
        </Button>
        {(data.active > 0 || data.failed > 0) && (
          <p role="status" className="ui-effects-summary">
            <Badge tone={data.failed > 0 ? 'danger' : 'info'} dot>
              {summary}
            </Badge>
          </p>
        )}
      </div>
      {open && (
        <div id="ui-effects-panel" className="ui-effects-panel">
          <p className="ui-effects-note">{t('apps.effects.intro')}</p>
          {list.error && <Notice tone="danger">{list.error}</Notice>}
          {(data.failed > 0 || failedOnly) && (
            <Checkbox
              label={t('apps.effects.failedOnly', { count: data.failed })}
              checked={failedOnly}
              onChange={(e) => setFailedOnly(e.target.checked)}
            />
          )}
          <EffectItems
            workspace={workspace}
            effects={shown}
            base={base}
            definition={definition}
            label={t('apps.effects.list')}
            onRetry={
              writable
                ? async (e) => {
                    if (
                      e.kind === 'run_agent' &&
                      allowAgentRetry &&
                      !(await allowAgentRetry(e.error?.code === 'app_agent_no_consent'))
                    )
                      return null
                    return retry(base, e)
                  }
                : undefined
            }
            changed={changed}
          />
          {olderError && <Notice tone="danger">{olderError}</Notice>}
          {more && (
            <Button size="sm" loading={loadingOlder} disabled={loadingOlder} onClick={showOlder}>
              {t('apps.effects.older')}
            </Button>
          )}
        </div>
      )}
    </section>
  )
}

async function retry(base: string, effect: AppEffect): Promise<AppEffect> {
  return api<AppEffect>(`${base}/effects/${effect.id}/retry`, { method: 'POST', body: {} })
}

export function EffectItems({
  workspace,
  effects,
  label,
  onRetry,
  changed,
  base,
  definition,
}: {
  base?: string
  definition?: AppDefinition
  workspace?: number
  effects: AppEffect[]
  label: string
  onRetry?: (e: AppEffect) => Promise<AppEffect | null>
  changed?: () => void
}) {
  const t = useT()
  const f = useFormat()
  const [busy, setBusy] = useState<number | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [notice, setNotice] = useState<string | null>(null)

  const doRetry = async (e: AppEffect) => {
    if (!onRetry) return
    setBusy(e.id)
    setNotice(null)
    try {
      const result = await onRetry(e)
      if (!result) return
      setError(null)
      setNotice(t('apps.effects.retried'))
    } catch (err) {
      setError(errorText(err))
    } finally {
      setBusy(null)
      changed?.()
    }
  }

  if (effects.length === 0) return <p className="ui-effects-note">{t('apps.effects.none')}</p>
  return (
    <>
      {error && <Notice tone="danger">{error}</Notice>}
      {notice && <Notice tone="success">{notice}</Notice>}
      <Rows label={label}>
        {effects.map((e) => {
          const what = detail(e, t, f)
          const meta = [
            e.id > 0 ? actionLabel(definition, e.action) : e.action,
            e.attempts > 0 ? t('apps.effects.tries', { count: e.attempts }) : '',
            e.next_attempt_at ? t('apps.effects.nextTry', { when: f.dateTime(e.next_attempt_at) }) : '',
          ]
            .filter(Boolean)
            .join(' · ')
          return (
            <Row
              key={e.id || `${e.kind}-${e.position}`}
              title={
                <>
                  {t(`apps.effects.kind.${e.kind}` as Key)}
                  {what && <span className="ui-effect-what">{what}</span>}
                </>
              }
              status={
                <Badge tone={STATUS_TONE[e.status] ?? 'neutral'} dot>
                  {e.kind === 'run_agent' && e.status === 'pending' && !e.error
                    ? t('apps.effects.working')
                    : t(`apps.effects.status.${e.status}` as Key)}
                </Badge>
              }
              detail={
                <>
                  <span className="ui-effect-line">
                    <EffectRecord base={base} definition={definition} effect={e} />
                    {meta && `${e.id > 0 ? ' · ' : ''}${meta}`}
                  </span>
                  {e.error && (
                    <span
                      className="ui-effect-line"
                      data-tone={e.status === 'failed' ? 'danger' : undefined}
                      role={e.status === 'failed' ? 'alert' : undefined}
                    >
                      {e.status === 'simulated'
                        ? t('apps.effects.preview.wouldFail', { error: failureText(e, t) })
                        : failureText(e, t)}
                    </span>
                  )}
                  {e.kind === 'run_agent' &&
                    (e.status === 'pending' || e.status === 'running') &&
                    e.conversation &&
                    workspace !== undefined && (
                      <span className="ui-effect-line">
                        <Link
                          className="ui-effect-link"
                          href={routePath({ workspace, section: 'conversations', item: String(e.conversation) })}
                        >
                          {t('apps.effects.conversation')}
                        </Link>
                      </span>
                    )}
                  {e.status === 'done' && e.result && workspace !== undefined && (
                    <span className="ui-effect-line">
                      <ResultLink workspace={workspace} effect={e} />
                    </span>
                  )}
                </>
              }
              actions={
                e.can_retry && onRetry ? (
                  <Button
                    size="sm"
                    loading={busy === e.id}
                    disabled={busy !== null}
                    aria-label={
                      e.error?.code === 'app_agent_no_consent'
                        ? t('apps.agentConsent.allowRetry')
                        : t('apps.effects.retryNamed', {
                            what: what || t(`apps.effects.kind.${e.kind}` as Key),
                          })
                    }
                    onClick={() => doRetry(e)}
                  >
                    {t(
                      e.error?.code === 'app_agent_no_consent' ? 'apps.agentConsent.allowRetry' : 'apps.effects.retry',
                    )}
                  </Button>
                ) : undefined
              }
            />
          )
        })}
      </Rows>
    </>
  )
}

function actionLabel(definition: AppDefinition | undefined, action: string): string {
  const groups = [definition?.components ?? [], ...(definition?.screens ?? []).map((screen) => screen.components ?? [])]
  const labels = new Set<string>()
  for (const group of groups) {
    const components = group.filter((value): value is Record<string, unknown> => !!value && typeof value === 'object')
    for (const component of components) {
      const event = (component.action as { event?: { name?: unknown } } | undefined)?.event
      if (event?.name !== action) continue
      const accessibility = component.accessibility as { label?: unknown } | undefined
      const child = components.find((item) => item.id === component.child)
      const label = accessibility?.label ?? child?.text
      if (typeof label === 'string' && label.trim()) labels.add(label.trim())
    }
  }
  return labels.size === 1 ? [...labels][0] : ''
}

function EffectRecord({ base, definition, effect }: { base?: string; definition?: AppDefinition; effect: AppEffect }) {
  const t = useT()
  const f = useFormat()
  const record = useLoad(
    () =>
      base && definition && effect.record > 0
        ? api<RecordHistory>(`${base}/records/${effect.record}/history`)
        : Promise.resolve(null),
    [base, definition, effect.record],
  )
  if (effect.id <= 0) return null
  const field = definition?.collection.fields[0]
  const value =
    field && record.data?.record.deleted_at === null
      ? shown(record.data.record.data[field.name], field.type, f, t, field)
      : ''
  return <>{value || t('apps.records.record', { id: String(effect.record) })}</>
}

const STATUS_TONE: Record<string, BadgeTone> = {
  pending: 'neutral',
  running: 'info',
  done: 'success',
  failed: 'danger',
  simulated: 'neutral',
}

function failureText(e: AppEffect, t: ReturnType<typeof useT>): string {
  const code = e.error?.code
  const key = `apps.effects.reply.${code}`
  if (e.kind === 'send_message' && code) {
    if (has(key)) return t(key as Key)
  }
  return codeText(code, e.error?.params, code ?? '')
}

function detail(e: AppEffect, t: ReturnType<typeof useT>, f: Pick<Format, 'number'>): string {
  const d = e.detail
  switch (e.kind) {
    case 'create_payment_link': {
      const n = Number(d.amount)
      if (!d.amount || !d.currency) return t('apps.effects.paymentLinkNoAmount')
      if (!Number.isFinite(n) || e.error?.code === 'integration_amount_refused') return `${d.amount} ${d.currency}`
      try {
        return f.number(n, { style: 'currency', currency: d.currency })
      } catch {
        return `${d.amount} ${d.currency}`
      }
    }
    case 'run_agent':
      return [d.result_field, d.prompt].filter(Boolean).join(' · ')
    case 'create_card':
      return d.title ?? ''
    case 'update_card':
      return d.column ? t('apps.effects.toColumn', { column: t(`boards.columns.${d.column}` as Key) }) : ''
    case 'create_document':
      return d.path ?? ''
    default:
      return d.path ?? ''
  }
}

function ResultLink({ workspace, effect }: { workspace: number; effect: AppEffect }) {
  const t = useT()
  const result = effect.result ?? {}
  const route = (result.route ?? {}) as Record<string, unknown>
  const where = (kind: Record<string, unknown>) => {
    const id = (key: string) =>
      Number.isInteger(Number(kind[key])) && Number(kind[key]) > 0 ? Number(kind[key]) : undefined
    return {
      workspace: id('workspace_id') ?? workspace,
      space: id('space_id'),
      board: id('board_id'),
      card: id('card_id'),
    }
  }
  const boards = (w: ReturnType<typeof where>) =>
    w.space === undefined
      ? null
      : routePath({ workspace: w.workspace, section: 'boards', item: boardItem(w.space, w.board, w.card) })
  const document = (w: ReturnType<typeof where>, path: unknown) =>
    w.space === undefined || typeof path !== 'string' || path === ''
      ? null
      : routePath({ workspace: w.workspace, section: 'knowledge', item: documentItem(w.space, path) })

  if (effect.kind === 'create_card' || effect.kind === 'update_card') {
    const w = where(result)
    const href = boards(w)
    if (!href || w.card === undefined) return null
    return (
      <Link className="ui-effect-link" href={href}>
        {t('apps.effects.result.card', { id: w.card })}
      </Link>
    )
  }
  if (effect.kind === 'create_document') {
    const path = typeof result.path === 'string' ? result.path : ''
    const href = document(where(result), path)
    return href ? (
      <Link className="ui-effect-link" href={href}>
        {t('apps.effects.result.document', { path })}
      </Link>
    ) : null
  }
  const w = where(route)
  if (route.kind === 'document') {
    const href = document(w, route.path)
    return href ? (
      <Link className="ui-effect-link" href={href}>
        {t('apps.effects.result.documentRoute')}
      </Link>
    ) : null
  }
  if (route.kind === 'board' || route.kind === 'card') {
    const href = boards(w)
    return href ? (
      <Link className="ui-effect-link" href={href}>
        {t('apps.effects.result.board')}
      </Link>
    ) : null
  }
  return null
}

export function EffectPreview({ workspace, effects }: { workspace?: number; effects: AppEffect[] }) {
  const t = useT()
  return (
    <section className="ui-effects-preview" aria-label={t('apps.effects.preview.title')}>
      <Notice tone="info" title={t('apps.effects.preview.title')}>
        {t(effects.length > 0 ? 'apps.effects.preview.intro' : 'apps.effects.preview.none')}
      </Notice>
      {effects.length > 0 && (
        <EffectItems workspace={workspace} effects={effects} label={t('apps.effects.preview.title')} />
      )}
    </section>
  )
}
