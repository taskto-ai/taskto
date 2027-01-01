import { useCallback, useEffect, useState } from 'react'
import { ApiError, type App, errorText, type Space } from '../api'
import { useAboutAttention } from '../apps/AppAbout'
import { unsupportedBy } from '../apps/capabilities'
import { useFormat, useT } from '../i18n'
import { Button } from '../ui/Button'
import { Heading } from '../ui/Heading'
import { Icon } from '../ui/Icon'
import { Notice } from '../ui/Notice'
import { downloadApp, type StorageStatus, storageStatus, UnsupportedRelease } from './download'
import { useOfflineData, useRuntime } from './hooks'
import { OutboxList } from './OutboxList'
import { NotSaved, StaleDownload, scopeKey } from './store'
import { notSavedText } from './transport'
import './OfflinePanel.css'

export function OfflinePanel({
  workspace,
  space,
  app,
  spaceInfo,
}: {
  workspace: number
  space: number
  app: App
  spaceInfo?: Space
}) {
  const t = useT()
  const f = useFormat()
  const { runtime, problem } = useRuntime()
  const scope = { workspace, space, app: app.id }
  const data = useOfflineData(runtime, scope)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [storage, setStorage] = useState<StorageStatus>({})
  const copy = data.downloads.find((d) => d.app === app.id && d.space === space && d.workspace === workspace)
  const live = app.live
  const refresh = useCallback(() => void storageStatus().then(setStorage), [])

  const disabled = spaceInfo?.offline_downloads === false
  const unsupported = live ? unsupportedBy(live) : []

  const download = async () => {
    if (!runtime) return
    setBusy(true)
    setError(null)
    try {
      await downloadApp(runtime.store, scope)
    } catch (e) {
      if (e instanceof StaleDownload) return
      setError(
        e instanceof NotSaved
          ? notSavedText(e)
          : e instanceof UnsupportedRelease
            ? t('apps.updateRequired.message')
            : e instanceof ApiError || e instanceof Error
              ? errorText(e)
              : String(e),
      )
    } finally {
      setBusy(false)
      refresh()
    }
  }
  const remove = async () => {
    if (!runtime) return
    try {
      await runtime.store.removeDownload(scope)
    } catch (e) {
      setError(errorText(e))
    }
  }

  const apps = { ...Object.fromEntries(data.downloads.map((d) => [d.key, d.name])), [scopeKey(scope)]: app.name }
  const stale = copy && live && live.number > copy.release
  const nearlyFull =
    storage.usage !== undefined &&
    storage.quota !== undefined &&
    storage.quota > 0 &&
    storage.usage / storage.quota >= 0.9
  const changesNeedYou = data.items.some((i) => !i.cleared && i.state === 'attention')
  useAboutAttention(
    'offline',
    problem === 'schema' ||
      !!error ||
      !!stale ||
      nearlyFull ||
      (!disabled && unsupported.length > 0 && !!runtime) ||
      changesNeedYou,
  )

  return (
    <section className="ui-offline" aria-label={t('offline.title')}>
      <MeasureStorage key={copy?.capturedAt ?? ''} measure={refresh} />
      <Heading level={3} size="subsection" className="ui-offline-title">
        <Icon name="offline" size={16} />
        {t('offline.title')}
      </Heading>
      {problem === 'schema' && <Notice tone="danger">{t('offline.schemaNewer')}</Notice>}
      {problem === 'unavailable' && <p className="ui-offline-note">{t('offline.unavailable')}</p>}
      {disabled && <p className="ui-offline-note">{t('offline.disabled')}</p>}
      {runtime && !disabled && (
        <>
          <div className="ui-offline-state">
            <p role="status" className="ui-offline-line">
              {copy ? (
                <>
                  <Icon name="check" size={16} />
                  {t('offline.readyLine', { count: copy.records, when: f.dateTime(copy.capturedAt) })}
                </>
              ) : (
                t('offline.notDownloaded')
              )}
            </p>
            <div className="ui-offline-actions">
              <Button
                size="sm"
                icon="download"
                loading={busy}
                disabled={busy || !live || unsupported.length > 0}
                aria-label={
                  copy
                    ? t('offline.downloadAgainNamed', { name: app.name })
                    : t('offline.downloadNamed', { name: app.name })
                }
                onClick={() => void download()}
              >
                {busy ? t('offline.downloading') : copy ? t('offline.downloadAgain') : t('offline.download')}
              </Button>
              {copy && (
                <Button
                  size="sm"
                  variant="ghost"
                  aria-label={t('offline.removeNamed', { name: app.name })}
                  onClick={() => void remove()}
                >
                  {t('offline.remove')}
                </Button>
              )}
            </div>
          </div>
          {copy?.truncated && (
            <p className="ui-offline-note">
              {t('offline.truncated', { records: f.number(copy.records), total: f.number(copy.total) })}
            </p>
          )}
          {copy?.scopeOf === 'own' && <p className="ui-offline-note">{t('offline.ownOnly')}</p>}
          {copy && !copy.canInsert && <p className="ui-offline-note">{t('offline.cantInsert')}</p>}
          {stale && live && <p className="ui-offline-note">{t('offline.newerRelease', { live: live.number })}</p>}
          {unsupported.length > 0 && <p className="ui-offline-note">{t('apps.updateRequired.message')}</p>}
          {error && <Notice tone="danger">{error}</Notice>}
          {(copy || error || nearlyFull) && (
            <p className="ui-offline-note">
              {storage.usage !== undefined && storage.quota !== undefined
                ? t('offline.storage', { usage: f.bytes(storage.usage), quota: f.bytes(storage.quota) })
                : t('offline.storageUnknown')}{' '}
              {storage.persisted === true
                ? t('offline.persisted')
                : storage.persisted === false
                  ? t('offline.notPersisted')
                  : ''}
            </p>
          )}
        </>
      )}
      {runtime && data.items.length > 0 && (
        <OutboxList
          runtime={runtime}
          items={data.items}
          status={data.status}
          apps={apps}
          downloads={data.downloads}
          headingLevel={4}
        />
      )}
    </section>
  )
}

function MeasureStorage({ measure }: { measure: () => void }) {
  useEffect(measure, [measure])
  return null
}
