import { useState } from 'react'
import type { ListedModel, ProviderModelList } from '../api'
import { useFormat, useT } from '../i18n'
import { Button } from '../ui/Button'
import { Checkbox } from '../ui/Checkbox'
import { Input } from '../ui/Input'
import { Alert } from './parts'
import './ModelChooser.css'

export const maxOffered = 100
const shownAtOnce = 200

export type Listing = {
  list: ProviderModelList | null
  error: string | null
  code?: string
  busy: boolean
}

export function ModelChooser({
  listing,
  chosen,
  onToggle,
  onFind,
  canFind,
}: {
  listing: Listing
  chosen: string[]
  onToggle: (id: string, on: boolean) => void
  onFind: () => void
  canFind: boolean
}) {
  const t = useT()
  const f = useFormat()
  const [query, setQuery] = useState('')
  const models = listing.list?.models ?? []
  const q = query.trim().toLowerCase()
  const matching = q ? models.filter((m) => m.id.toLowerCase().includes(q) || m.name.toLowerCase().includes(q)) : models
  const shown = matching.slice(0, shownAtOnce)
  const full = chosen.length >= maxOffered
  const fetched = listing.list?.fetched_at
  return (
    <fieldset className="settings-fieldset model-chooser">
      <legend>{t('settings.providers.listed.title')}</legend>
      <div className="settings-actions">
        <Button type="button" icon="search" loading={listing.busy} disabled={!canFind} onClick={onFind}>
          {listing.list ? t('settings.providers.listed.refresh') : t('settings.providers.listed.find')}
        </Button>
        <span className="settings-muted" role="status">
          {listing.list
            ? t('settings.providers.listed.count', { count: models.length, chosen: chosen.length, max: maxOffered })
            : t('settings.providers.listed.hint')}
          {fetched && ` ${t('settings.providers.listed.fetched', { when: f.dateTime(fetched) })}`}
        </span>
      </div>
      <Alert error={listing.error} code={listing.code} />
      {models.length > 0 && (
        <>
          <Input
            type="search"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            aria-label={t('settings.providers.listed.search')}
            placeholder={t('settings.providers.listed.search')}
            spellCheck={false}
          />
          <div className="model-chooser-list">
            {shown.map((m) => (
              <Checkbox
                key={m.id}
                label={<ModelLabel model={m} />}
                checked={chosen.includes(m.id)}
                disabled={full && !chosen.includes(m.id)}
                onChange={(e) => onToggle(m.id, e.target.checked)}
              />
            ))}
            {matching.length === 0 && <p className="settings-muted">{t('settings.providers.listed.noMatch')}</p>}
          </div>
          {matching.length > shown.length && (
            <p className="settings-muted">
              {t('settings.providers.listed.more', { shown: shown.length, count: matching.length })}
            </p>
          )}
          <p className="settings-muted">{t('settings.providers.listed.rest')}</p>
        </>
      )}
    </fieldset>
  )
}

function ModelLabel({ model: m }: { model: ListedModel }) {
  const t = useT()
  const f = useFormat()
  return (
    <span className="model-chooser-label">
      <code>{m.id}</code>
      {m.name !== m.id && <span>{m.name}</span>}
      {m.context_window && (
        <span className="settings-muted">
          {t('settings.providers.listed.context', { tokens: f.number(m.context_window, { notation: 'compact' }) })}
        </span>
      )}
    </span>
  )
}
