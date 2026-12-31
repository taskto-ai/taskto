import { useState } from 'react'
import { ApiError, errorText } from '../api'
import { useFormat, useT } from '../i18n'
import { Badge, type BadgeTone } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Heading } from '../ui/Heading'
import { Notice } from '../ui/Notice'
import { Row, Rows } from '../ui/Rows'
import { Spinner } from '../ui/Spinner'
import { holdItem, releaseItem, retryItem } from './choices'
import { DiscardButton } from './DiscardButton'
import { useWriter } from './hooks'
import { Resolve } from './Resolve'
import type { Runtime } from './runtime'
import { type Download, kindOf, NotWriter, type OutboxItem } from './store'
import { RESOLVE, type SyncStatus, waitsForEarlier } from './sync'
import { WriterNotice } from './WriterNotice'
import './OutboxList.css'

function summaryOf(item: OutboxItem): string | undefined {
  if (kindOf(item) === 'insert') {
    for (const [name, v] of Object.entries(item.action.context)) {
      if (item.attachments.some((a) => a.field === name)) continue
      if (typeof v === 'string' && v.trim()) return v.trim().slice(0, 60)
      if (typeof v === 'number') return String(v)
    }
    return undefined
  }
  const values = [...Object.entries(item.original ?? {}), ...Object.entries(item.action.context)].filter(
    ([name]) => name !== 'id',
  )
  const text = values.find(([, v]) => typeof v === 'string' && v.trim())
  if (text) return (text[1] as string).trim().slice(0, 60)
  const number = values.find(([, v]) => typeof v === 'number')
  return number ? String(number[1]) : undefined
}

export function SyncNotice({ status, waiting }: { status: SyncStatus; waiting: number }) {
  const t = useT()
  if (waiting === 0 && !status.paused) return null
  return (
    <p className="ui-outbox-note" role="status">
      {status.paused === 'session' ? (
        t('offline.sync.paused')
      ) : status.paused === 'account' ? (
        t('offline.sync.account')
      ) : !status.online ? (
        t('offline.sync.offline')
      ) : status.running ? (
        <>
          <Spinner size="sm" /> {t('offline.sync.running')}
        </>
      ) : null}
    </p>
  )
}

export function OutboxList({
  runtime,
  items,
  status,
  apps,
  downloads = [],
  headingLevel = 2,
}: {
  runtime: Runtime
  items: OutboxItem[]
  status: SyncStatus
  apps: Record<string, string>
  downloads?: Download[]
  headingLevel?: 2 | 4
}) {
  const t = useT()
  const f = useFormat()
  const [resolving, setResolving] = useState<string | null>(null)
  const [notice, setNotice] = useState<string | null>(null)
  const writer = useWriter(runtime)
  const act = (go: () => Promise<unknown>) =>
    void go().then(
      () => setNotice(null),
      (e) => setNotice(e instanceof NotWriter ? t('errors.offline_not_writer') : errorText(e)),
    )
  const shown = items.filter((i) => !i.cleared)
  const synced = shown.filter((i) => i.state === 'synced')
  const waiting = items.filter((i) => i.state !== 'synced')

  return (
    <section className="ui-outbox" aria-label={t('offline.queue.title')}>
      <header className="ui-outbox-head">
        <Heading level={headingLevel} size="subsection">
          {t('offline.queue.title')}
        </Heading>
        {waiting.length > 0 && (
          <span className="ui-outbox-note">{t('offline.queue.waiting', { count: waiting.length })}</span>
        )}
        {waiting.length > 0 && (
          <Button size="sm" onClick={() => act(() => (writer ? runtime.engine.retry() : runtime.engine.run()))}>
            {t('offline.sync.now')}
          </Button>
        )}
      </header>
      <WriterNotice runtime={runtime} />
      <SyncNotice status={status} waiting={waiting.length} />
      {notice && <Notice tone="danger">{notice}</Notice>}
      {shown.length === 0 && <p className="ui-outbox-note">{t('offline.queue.none')}</p>}
      {shown.length > 0 && (
        <Rows label={t('offline.queue.title')}>
          {shown.map((item) => {
            const app = apps[item.scopeKey] ?? ''
            const summary = summaryOf(item)
            const kind = kindOf(item)
            const name =
              kind === 'update'
                ? summary
                  ? t('offline.queue.itemChange', { app, summary })
                  : t('offline.queue.itemChangeAny', { app })
                : kind === 'delete'
                  ? summary
                    ? t('offline.queue.itemDelete', { app, summary })
                    : t('offline.queue.itemDeleteAny', { app })
                  : summary
                    ? t('offline.queue.item', { app, summary })
                    : t('offline.queue.itemNew', { app })
            const settle = item.state === 'attention' && item.attention !== undefined && RESOLVE.has(item.attention)
            const reviewable =
              item.state === 'attention' &&
              (settle || item.attention === 'refused' || item.attention === 'outdated') &&
              !(kind === 'insert' && (item.attention === 'conflict' || item.attention === 'deleted'))
            const uploaded = item.attachments.filter((a) => a.state === 'uploaded' && a.serverId).length
            const lines = [
              item.attachments.length > 0
                ? t('offline.queue.photos', { uploaded, total: item.attachments.length })
                : '',
              item.state === 'synced' ? t('offline.queue.syncedNote') : '',
              item.state !== 'synced' && kind !== 'insert' ? t('offline.queue.pendingNote') : '',
              item.state === 'queued' && waitsForEarlier(item, items) ? t('offline.queue.waitsEarlier') : '',
              item.state === 'queued' && item.attempts > 0
                ? `${t('offline.queue.attempts', { count: item.attempts })}${
                    item.nextAttemptAt ? ` ${t('offline.queue.next', { when: f.relative(item.nextAttemptAt) })}` : ''
                  }`
                : '',
            ].filter(Boolean)
            return (
              <Row
                key={item.id}
                title={name}
                status={
                  <Badge tone={toneOf(item)} dot>
                    {t(`offline.state.${item.state}`)}
                  </Badge>
                }
                detail={
                  <>
                    {lines.map((line) => (
                      <span key={line} className="ui-outbox-line">
                        {line}
                      </span>
                    ))}
                    {item.state === 'attention' && item.attention && (
                      <span role="alert" className="ui-outbox-line" data-tone="danger">
                        {t(`offline.attention.${item.attention}`, {
                          error: item.error
                            ? errorText(
                                new ApiError(item.error.status ?? 0, item.error.message, {
                                  code: item.error.code,
                                  params: item.error.params,
                                }),
                              )
                            : '',
                          count: item.attempts,
                        })}
                      </span>
                    )}
                  </>
                }
                actionsBelow
                actions={
                  writer &&
                  item.state !== 'synced' &&
                  item.state !== 'syncing' && (
                    <>
                      {reviewable && (
                        <Button
                          size="sm"
                          aria-label={t('offline.queue.reviewNamed', { name })}
                          aria-expanded={resolving === item.id}
                          onClick={() => setResolving(resolving === item.id ? null : item.id)}
                        >
                          {t('offline.queue.review')}
                        </Button>
                      )}
                      {(item.state === 'queued' || (item.state === 'attention' && !settle)) && (
                        <Button
                          size="sm"
                          aria-label={t('offline.queue.retryNamed', { name })}
                          onClick={() => act(() => retryItem(runtime, item))}
                        >
                          {t('offline.queue.retry')}
                        </Button>
                      )}
                      {(item.state === 'queued' || item.state === 'attention') && (
                        <Button
                          size="sm"
                          variant="ghost"
                          aria-label={t('offline.queue.holdNamed', { name })}
                          onClick={() => act(() => holdItem(runtime, item))}
                        >
                          {t('offline.queue.hold')}
                        </Button>
                      )}
                      {item.state === 'draft' && (
                        <Button
                          size="sm"
                          aria-label={t('offline.queue.sendNamed', { name })}
                          onClick={() => act(() => releaseItem(runtime, item))}
                        >
                          {t('offline.queue.send')}
                        </Button>
                      )}
                      <span className="ui-outbox-discard">
                        <DiscardButton
                          runtime={runtime}
                          item={item}
                          name={name}
                          onDone={() => setNotice(null)}
                          onError={setNotice}
                          onClosed={() => setNotice(t('offline.queue.discardClosed'))}
                        />
                      </span>
                    </>
                  )
                }
              >
                {writer && resolving === item.id && reviewable && (
                  <Resolve
                    runtime={runtime}
                    item={item}
                    download={downloads.find((d) => d.key === item.scopeKey)}
                    name={name}
                    onClose={() => setResolving(null)}
                    onDiscardClosed={() => setNotice(t('offline.queue.discardClosed'))}
                  />
                )}
              </Row>
            )
          })}
        </Rows>
      )}
      {writer && synced.length > 0 && (
        <Button
          size="sm"
          variant="ghost"
          onClick={() =>
            act(() =>
              Promise.all(
                synced.map((i) =>
                  runtime.store.updateItem(i.id, (x) => (x.state === 'synced' ? { ...x, cleared: true } : undefined), {
                    guarded: true,
                  }),
                ),
              ),
            )
          }
        >
          {t('offline.queue.clearSynced')}
        </Button>
      )}
    </section>
  )
}

export function toneOf(item: OutboxItem): BadgeTone {
  switch (item.state) {
    case 'syncing':
      return 'info'
    case 'synced':
      return 'success'
    case 'attention':
      return item.attention === 'refused' || item.attention === 'gave_up' ? 'danger' : 'warning'
    default:
      return 'neutral'
  }
}
