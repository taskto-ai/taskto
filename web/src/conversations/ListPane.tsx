import { type CSSProperties, type KeyboardEvent, type PointerEvent, type RefObject, useRef } from 'react'
import { clampSideWidth, DEFAULT_SIDE_WIDTH, MAX_SIDE_WIDTH, MIN_SIDE_WIDTH } from '../desk/side'
import { useT } from '../i18n'
import { PHONE, useMediaQuery, usePageNarrow } from '../media'
import { usePlaceSide } from '../router'
import './ListPane.css'

export const PANE_KEY_STEP = 16

export type ListPane = {
  compact: boolean
  collapsed: boolean
  width: number
  style: CSSProperties | undefined
  setCollapsed: (collapsed: boolean) => void
  setWidth: (width: number) => void
}

export function useListPane(container: RefObject<HTMLElement | null>): ListPane {
  const { side, setSide } = usePlaceSide()
  const phone = useMediaQuery(PHONE)
  const narrow = usePageNarrow(container)
  const compact = phone || narrow
  const collapsed = side?.collapsed ?? false
  const width = side?.width ?? DEFAULT_SIDE_WIDTH
  return {
    compact,
    collapsed: collapsed && !compact,
    width,
    style: side ? ({ '--ui-chat-pane-width': `${side.width}px` } as CSSProperties) : undefined,
    setCollapsed: (next) => setSide({ collapsed: next, width }),
    setWidth: (next) => setSide({ collapsed, width: clampSideWidth(next) }),
  }
}

type Drag = { pointer: number; from: number; width: number; sign: number }

export function ListResizer({
  width,
  container,
  onResize,
}: {
  width: number
  container: RefObject<HTMLElement | null>
  onResize: (width: number) => void
}) {
  const t = useT()
  const drag = useRef<Drag | null>(null)
  const rtl = () => container.current !== null && getComputedStyle(container.current).direction === 'rtl'

  const keyDown = (e: KeyboardEvent) => {
    const grow = rtl() ? 'ArrowLeft' : 'ArrowRight'
    const shrink = rtl() ? 'ArrowRight' : 'ArrowLeft'
    if (e.key === grow) onResize(width + PANE_KEY_STEP)
    else if (e.key === shrink) onResize(width - PANE_KEY_STEP)
    else if (e.key === 'Home') onResize(MIN_SIDE_WIDTH)
    else if (e.key === 'End') onResize(MAX_SIDE_WIDTH)
    else return
    e.preventDefault()
  }

  const down = (e: PointerEvent<HTMLElement>) => {
    if (e.button !== 0) return
    e.currentTarget.setPointerCapture?.(e.pointerId)
    drag.current = { pointer: e.pointerId, from: e.clientX, width, sign: rtl() ? -1 : 1 }
  }

  const move = (e: PointerEvent<HTMLElement>) => {
    const d = drag.current
    if (!d || d.pointer !== e.pointerId) return
    onResize(d.width + (e.clientX - d.from) * d.sign)
  }

  const end = (e: PointerEvent<HTMLElement>) => {
    if (drag.current?.pointer !== e.pointerId) return
    drag.current = null
    e.currentTarget.releasePointerCapture?.(e.pointerId)
  }

  return (
    <hr
      tabIndex={0}
      className="ui-chat-pane-resizer"
      aria-orientation="vertical"
      aria-label={t('conversations.pane.resize')}
      aria-valuenow={width}
      aria-valuemin={MIN_SIDE_WIDTH}
      aria-valuemax={MAX_SIDE_WIDTH}
      onKeyDown={keyDown}
      onPointerDown={down}
      onPointerMove={move}
      onPointerUp={end}
      onPointerCancel={end}
      onLostPointerCapture={end}
    />
  )
}
