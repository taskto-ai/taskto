import { type RefObject, useEffect, useId, useRef } from 'react'
import { useT } from '../i18n'
import { Link, routePath } from '../router'
import { SECTION_LABEL } from '../shell/nav'
import { GroupLabel } from '../ui/GroupLabel'
import { Input } from '../ui/Input'
import type { Area, TabInfo } from './areas'
import { requestSettingFocus } from './focusRequest'
import { useServerHelp } from './serverHelp'
import { filterTabs, inAreas } from './tabSearch'
import './SettingsFilter.css'

const SHOWN_SETTINGS = 6

export function FilterBox({
  value,
  onChange,
  inputRef,
}: {
  value: string
  onChange: (next: string) => void
  inputRef: RefObject<HTMLInputElement | null>
}) {
  const t = useT()
  return (
    <search className="settings-filter">
      <Input
        ref={inputRef}
        type="search"
        value={value}
        autoComplete="off"
        spellCheck={false}
        aria-label={t('settings.filter.label')}
        placeholder={t('settings.filter.placeholder')}
        onChange={(e) => onChange(e.target.value)}
      />
    </search>
  )
}

export function useFilterEscape(query: string, clear: () => void) {
  const inputRef = useRef<HTMLInputElement>(null)
  const regionRef = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const region = regionRef.current
    if (!region || query === '') return
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return
      e.preventDefault()
      e.stopPropagation()
      clear()
      inputRef.current?.focus()
    }
    region.addEventListener('keydown', onKeyDown)
    return () => region.removeEventListener('keydown', onKeyDown)
  }, [query, clear])
  return { inputRef, regionRef }
}

export function FilterResults({
  query,
  tabs,
  areas,
  workspace,
  workspaceName,
  current,
  onPick,
}: {
  query: string
  tabs: readonly TabInfo[]
  areas: readonly Area[]
  workspace: number
  workspaceName: string
  current: TabInfo
  onPick: () => void
}) {
  const t = useT()
  const settingHelp = useServerHelp()
  const id = useId()
  const hits = filterTabs(tabs, query, { t, settingHelp, workspaceName })
  const grouped = inAreas(hits, areas)
  const href = (x: TabInfo) => routePath({ workspace, section: x.area, item: x.tab })
  return (
    <div className="settings-results">
      <p className="settings-results-summary" role="status">
        {hits.length === 0
          ? t('settings.filter.none', { query: query.trim() })
          : t('settings.filter.count', { count: hits.length })}
      </p>
      {grouped.map(({ area, hits: inArea }) => {
        const heading = `${id}-${area}`
        return (
          <div key={area}>
            <GroupLabel id={heading} className="settings-nav-label">
              {t(SECTION_LABEL[area])}
            </GroupLabel>
            <ul className="settings-nav-group" aria-labelledby={heading}>
              {inArea.map(({ info, settings }) => (
                <li key={`${info.area}:${info.tab}`}>
                  <Link
                    className="settings-nav-link settings-result-link"
                    href={href(info)}
                    aria-current={info === current ? 'page' : undefined}
                    onClick={onPick}
                  >
                    <span>{t(info.label)}</span>
                    <span className="settings-result-group">{t(info.group)}</span>
                  </Link>
                  {settings.length > 0 && (
                    <ul className="settings-result-settings">
                      {settings.slice(0, SHOWN_SETTINGS).map((s) => (
                        <li key={s.name}>
                          <Link
                            className="settings-nav-link settings-result-setting"
                            href={href(info)}
                            onClick={() => {
                              requestSettingFocus(workspace, s.name)
                              onPick()
                            }}
                          >
                            {s.label}
                          </Link>
                        </li>
                      ))}
                      {settings.length > SHOWN_SETTINGS && (
                        <li className="settings-result-more">
                          {t('settings.filter.more', { count: settings.length - SHOWN_SETTINGS })}
                        </li>
                      )}
                    </ul>
                  )}
                </li>
              ))}
            </ul>
          </div>
        )
      })}
    </div>
  )
}
