import { type MouseEvent, useEffectEvent, useLayoutEffect, useRef } from 'react'
import { useT } from '../i18n'
import { GroupLabel } from '../ui/GroupLabel'
import { place, scrolledAway } from '../ui/place'
import { MENTION_KINDS, type MentionItem } from './mentionSearch'

export function optionId(id: string, n: number): string {
  return `${id}-option-${n}`
}

export function MentionMenu({
  id,
  label,
  note,
  items,
  current,
  onChoose,
  onDismiss,
}: {
  id: string
  label: string
  note?: string | null
  items: MentionItem[]
  current: number
  onChoose: (item: MentionItem) => void
  onDismiss: () => void
}) {
  const t = useT()
  const dismiss = useEffectEvent(onDismiss)
  const list = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    const menu = list.current
    const composer = menu?.parentElement
    if (!menu || !composer) return
    const viewport = window.visualViewport
    const margin = 8
    const position = () => {
      const a = composer.getBoundingClientRect()
      const x = viewport?.offsetLeft ?? 0
      const y = viewport?.offsetTop ?? 0
      const width = viewport?.width ?? document.documentElement.clientWidth
      const height = viewport?.height ?? window.innerHeight
      const scroll = menu.scrollTop
      menu.style.inlineSize = `${Math.min(a.width, width - 2 * margin)}px`
      menu.style.removeProperty('--mention-room')
      const p = place(
        { top: a.top - y, left: a.left - x, width: a.width, height: a.height },
        menu.getBoundingClientRect(),
        { width, height },
        { dir: getComputedStyle(composer).direction === 'rtl' ? 'rtl' : 'ltr', align: 'start', gap: 12, margin },
      )
      menu.style.top = `${p.top + y}px`
      menu.style.left = `${p.left + x}px`
      menu.style.setProperty('--mention-room', `${p.maxHeight}px`)
      menu.scrollTop = scroll
    }
    const follow = (event: Event) => {
      if (event.target instanceof Node && menu.contains(event.target)) return
      if (scrolledAway(composer)) dismiss()
      else position()
    }
    menu.showPopover()
    position()
    const resized = () => {
      position()
      menu.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: 'nearest' })
    }
    const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(resized)
    observer?.observe(composer)
    observer?.observe(menu)
    window.addEventListener('scroll', follow, true)
    window.addEventListener('resize', position)
    viewport?.addEventListener('resize', position)
    viewport?.addEventListener('scroll', position)
    return () => {
      observer?.disconnect()
      window.removeEventListener('scroll', follow, true)
      window.removeEventListener('resize', position)
      viewport?.removeEventListener('resize', position)
      viewport?.removeEventListener('scroll', position)
      menu.hidePopover()
    }
  }, [])
  const keepFocus = (e: MouseEvent) => e.preventDefault()
  if (items.length === 0) {
    return (
      <div
        ref={list}
        popover="manual"
        className="ui-chat-mention-menu"
        id={`${id}-menu`}
        role="status"
        aria-label={label}
      >
        {note && <p className="ui-chat-mention-note">{note}</p>}
      </div>
    )
  }
  return (
    <div
      ref={list}
      popover="manual"
      className="ui-chat-mention-menu"
      id={`${id}-menu`}
      role="listbox"
      aria-label={label}
      onMouseDown={keepFocus}
    >
      {MENTION_KINDS.map((kind) => {
        const group = items.map((item, n) => ({ item, n })).filter(({ item }) => item.kind === kind)
        if (group.length === 0) return null
        return (
          <div key={kind} className="ui-chat-mention-group">
            <GroupLabel as="div" className="ui-chat-mention-heading" role="presentation">
              {t(`conversations.mentionGroup.${kind}`)}
            </GroupLabel>
            {group.map(({ item, n }) => (
              <div
                key={item.key}
                id={optionId(id, n)}
                role="option"
                tabIndex={-1}
                aria-selected={n === current}
                className="ui-chat-mention-option"
                onClick={() => onChoose(item)}
                onKeyDown={(e) => {
                  if (e.key !== 'Enter' && e.key !== ' ') return
                  e.preventDefault()
                  onChoose(item)
                }}
              >
                <span className="ui-chat-mention-label">{item.label}</span>
                {item.detail && <span className="ui-chat-mention-detail">{item.detail}</span>}
              </div>
            ))}
          </div>
        )
      })}
    </div>
  )
}
