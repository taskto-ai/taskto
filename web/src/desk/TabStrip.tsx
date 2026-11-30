import { type KeyboardEvent, useEffect, useRef } from 'react'
import { useT } from '../i18n'
import { IconButton } from '../ui/IconButton'
import '../ui/Tabs.css'

export const tabDomId = (id: string) => `desk-tab-${id}`
export const panelDomId = (group: string) => `desk-panel-${group}`

export function TabStrip({
  group,
  tabs,
  active,
  closable,
  onActivate,
  onClose,
  onNew,
  onSplit,
}: {
  group: string
  tabs: { id: string; title: string }[]
  active: string
  closable: boolean
  onActivate: (id: string) => void
  onClose: (id: string) => void
  onNew: () => void
  onSplit: () => void
}) {
  const t = useT()
  const list = useRef<HTMLDivElement>(null)
  const root = useRef<HTMLDivElement>(null)
  const wanted = useRef<string | null>(null)

  const keyDown = (e: KeyboardEvent) => {
    const el = list.current
    if (!el) return
    const buttons = [...el.querySelectorAll<HTMLElement>('[role="tab"]')]
    const from = buttons.indexOf(document.activeElement as HTMLElement)
    if (from < 0) return
    const rtl = getComputedStyle(el).direction === 'rtl'
    let to = -1
    if (e.key === (rtl ? 'ArrowLeft' : 'ArrowRight')) to = (from + 1) % buttons.length
    else if (e.key === (rtl ? 'ArrowRight' : 'ArrowLeft')) to = (from - 1 + buttons.length) % buttons.length
    else if (e.key === 'Home') to = 0
    else if (e.key === 'End') to = buttons.length - 1
    wanted.current = to < 0 ? null : tabs[to].id
    if (to < 0) return
    e.preventDefault()
    onActivate(tabs[to].id)
  }

  useEffect(() => {
    const leave = (e: FocusEvent) => {
      const pane = root.current?.parentElement
      if (pane && e.target instanceof Node && !pane.contains(e.target)) wanted.current = null
    }
    document.addEventListener('focusin', leave)
    return () => document.removeEventListener('focusin', leave)
  }, [])

  useEffect(() => {
    if (wanted.current !== active) return
    wanted.current = null
    document.getElementById(tabDomId(active))?.focus()
  }, [active])

  return (
    <div ref={root} className="desk-strip">
      <div ref={list} className="desk-tabs" role="tablist" aria-label={t('desk.tabs')} onKeyDown={keyDown}>
        {tabs.map((tab) => {
          const selected = tab.id === active
          return (
            <div key={tab.id} className="desk-tab" role="presentation">
              <button
                type="button"
                role="tab"
                id={tabDomId(tab.id)}
                aria-selected={selected}
                aria-controls={selected ? panelDomId(group) : undefined}
                tabIndex={selected ? 0 : -1}
                className="ui-tab desk-tab-button"
                onClick={() => {
                  wanted.current = null
                  onActivate(tab.id)
                }}
              >
                <span className="ui-tab-label">{tab.title}</span>
              </button>
              {closable && (
                <IconButton
                  icon="close"
                  size="sm"
                  label={t('desk.closeTab', { title: tab.title })}
                  className="desk-tab-close"
                  tabIndex={selected ? 0 : -1}
                  onClick={() => onClose(tab.id)}
                />
              )}
            </div>
          )
        })}
      </div>
      <div className="desk-strip-actions">
        <IconButton icon="plus" size="sm" label={t('desk.newTab')} onClick={onNew} />
        <IconButton icon="boards" size="sm" label={t('desk.split')} onClick={onSplit} />
      </div>
    </div>
  )
}
