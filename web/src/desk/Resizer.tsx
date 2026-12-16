import { type KeyboardEvent, type PointerEvent, type RefObject, useRef } from 'react'
import { useT } from '../i18n'
import { MAX_SIZE, MIN_SIZE } from './layout'

export const RESIZE_STEP = 0.05

const round = (n: number) => Math.round(n * 1e4) / 1e4

type Drag = {
  pointer: number
  from: number
  first: number
  length: number
  sign: number
  count: number
  index: number
}

export function Resizer({
  axis,
  sizes,
  index,
  container,
  extent,
  onResize,
  onFocusBar,
  onBlurBar,
}: {
  axis: 'row' | 'column'
  sizes: number[]
  index: number
  container: RefObject<HTMLElement | null>
  extent: number
  onResize: (sizes: number[]) => void
  onFocusBar?: () => void
  onBlurBar?: () => void
}) {
  const t = useT()
  const drag = useRef<Drag | null>(null)
  const pair = sizes[index] + sizes[index + 1]
  const lo = Math.max(MIN_SIZE, pair - MAX_SIZE)
  const hi = Math.min(MAX_SIZE, pair - MIN_SIZE)
  const rtl = () => container.current !== null && getComputedStyle(container.current).direction === 'rtl'

  const setFirst = (first: number) => {
    if (!Number.isFinite(first) || !Number.isFinite(pair)) return
    const value = round(Math.min(hi, Math.max(lo, first)))
    if (value === sizes[index]) return
    const next = [...sizes]
    next[index] = value
    next[index + 1] = round(pair - value)
    onResize(next)
  }

  const keyDown = (e: KeyboardEvent) => {
    const forward = axis === 'row' ? (rtl() ? 'ArrowLeft' : 'ArrowRight') : 'ArrowDown'
    const back = axis === 'row' ? (rtl() ? 'ArrowRight' : 'ArrowLeft') : 'ArrowUp'
    const first = sizes[index]
    if (e.key === forward) setFirst(first + RESIZE_STEP)
    else if (e.key === back) setFirst(first - RESIZE_STEP)
    else if (e.key === 'Enter') setFirst(pair / 2)
    else if (e.key === 'Home') setFirst(lo)
    else if (e.key === 'End') setFirst(hi)
    else return
    e.preventDefault()
  }

  const down = (e: PointerEvent<HTMLElement>) => {
    if (e.button !== 0) return
    const box = container.current?.getBoundingClientRect()
    const size = axis === 'row' ? box?.width : box?.height
    const length = size ? size * extent : 0
    if (!length) return
    e.currentTarget.setPointerCapture?.(e.pointerId)
    drag.current = {
      pointer: e.pointerId,
      from: axis === 'row' ? e.clientX : e.clientY,
      first: sizes[index],
      length,
      sign: axis === 'row' && rtl() ? -1 : 1,
      count: sizes.length,
      index,
    }
  }

  const move = (e: PointerEvent<HTMLElement>) => {
    const d = drag.current
    if (!d || d.pointer !== e.pointerId) return
    const at = axis === 'row' ? e.clientX : e.clientY
    if (sizes.length !== d.count || index !== d.index) {
      drag.current = { ...d, from: at, first: sizes[index], count: sizes.length, index }
      return
    }
    setFirst(d.first + ((at - d.from) / d.length) * d.sign)
  }

  const end = (e: PointerEvent<HTMLElement>) => {
    if (drag.current?.pointer !== e.pointerId) return
    drag.current = null
    e.currentTarget.releasePointerCapture?.(e.pointerId)
  }

  return (
    <hr
      tabIndex={0}
      className="desk-resizer"
      data-axis={axis}
      aria-orientation={axis === 'row' ? 'vertical' : 'horizontal'}
      aria-label={t('desk.resize')}
      aria-valuenow={Math.round(sizes[index] * 100)}
      aria-valuemin={Math.round(lo * 100)}
      aria-valuemax={Math.round(hi * 100)}
      onKeyDown={keyDown}
      onDoubleClick={() => setFirst(pair / 2)}
      aria-description={t('desk.balance')}
      onFocus={onFocusBar}
      onBlur={onBlurBar}
      onPointerDown={down}
      onPointerMove={move}
      onPointerUp={end}
      onPointerCancel={end}
      onLostPointerCapture={end}
    />
  )
}
