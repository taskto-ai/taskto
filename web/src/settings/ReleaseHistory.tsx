import { useState } from 'react'
import { ApiError, api, ws } from '../api'
import type { ReleaseNotes } from '../api.gen'
import { pickHighlights } from '../home/highlights'
import { useLocale, useT } from '../i18n'
import { useLoad } from '../load'
import { Button } from '../ui/Button'
import { Alert, Loading, Section } from './parts'

export function ReleaseHistory({ workspace }: { workspace: number }) {
  const t = useT()
  const locale = useLocale()
  const [before, setBefore] = useState('')
  const { data, error, loading, reload } = useLoad(
    () =>
      api<ReleaseNotes>(`${ws(workspace)}/releases?history&before=${encodeURIComponent(before)}`).catch((e) => {
        if (e instanceof ApiError && e.status === 404) return null
        throw e
      }),
    [workspace, before],
  )
  if (data === null || (!before && data && !data.notes?.length)) return null
  return (
    <Section title={t('home.release.history')}>
      <Alert error={error} />
      {error && <Button onClick={reload}>{t('home.release.retry')}</Button>}
      {loading && <Loading lines={2} />}
      {data?.notes?.map((note) => (
        <details className="settings-release" key={note.version}>
          <summary>{t('home.release.title', { version: note.version })}</summary>
          <div className="ui-release-text" dir="auto">
            {pickHighlights(note, locale)}
          </div>
        </details>
      ))}
      <div className="settings-actions">
        {before && <Button onClick={() => setBefore('')}>{t('home.release.latest')}</Button>}
        {data?.before && <Button onClick={() => setBefore(data.before ?? '')}>{t('home.release.older')}</Button>}
      </div>
    </Section>
  )
}
