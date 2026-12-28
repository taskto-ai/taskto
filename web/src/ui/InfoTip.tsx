import {
  type FocusEvent as ReactFocusEvent,
  type MouseEvent as ReactMouseEvent,
  type ReactNode,
  type PointerEvent as ReactPointerEvent,
  useCallback,
  useEffect,
  useId,
  useRef,
  useState,
} from 'react'
import { IconButton } from './IconButton'
import { place as placeBox, scrolledAway } from './place'
import { CLOSE_DELAY_MS, OPEN_DELAY_MS } from './Tooltip'
import { useTopLayer, useUnderModal } from './topLayer'
import './InfoTip.css'

export interface InfoTipProps {
  label: string
  children: ReactNode
  size?: 'md' | 'sm'
}

interface OpenTip {
  close: () => void
  held: () => boolean
}

let shown: OpenTip | null = null

export function InfoTip({ label, children, size = 'sm' }: InfoTipProps) {
  const id = useId()
  const root = useRef<HTMLSpanElement>(null)
  const button = useRef<HTMLButtonElement>(null)
  const panel = useRef<HTMLElement>(null)
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const hovered = useRef(false)
  const pinned = useRef(false)
  const self = useRef<OpenTip | null>(null)
  const [open, setOpen] = useState(false)
  const underModal = useUnderModal(root)

  const close = useCallback(() => {
    clearTimeout(timer.current)
    pinned.current = false
    if (shown === self.current) shown = null
    if (panel.current?.contains(document.activeElement)) button.current?.focus({ preventScroll: true })
    setOpen(false)
  }, [])

  const show = useCallback(() => {
    clearTimeout(timer.current)
    if (underModal()) return
    self.current ??= {
      close,
      held: () => pinned.current || Boolean(root.current?.contains(document.activeElement)),
    }
    if (shown !== self.current) shown?.close()
    shown = self.current
    setOpen(true)
  }, [close, underModal])

  useEffect(
    () => () => {
      clearTimeout(timer.current)
      if (shown === self.current) shown = null
    },
    [],
  )

  const place = useCallback(() => {
    const el = panel.current
    const anchor = button.current
    if (!el || !anchor) return
    const a = anchor.getBoundingClientRect()
    const scrolled = el.scrollTop
    el.style.maxBlockSize = ''
    const p = placeBox(
      { top: a.top, left: a.left, width: a.width, height: a.height },
      { width: el.offsetWidth, height: el.offsetHeight },
      { width: document.documentElement.clientWidth, height: window.innerHeight },
      { dir: getComputedStyle(anchor).direction === 'rtl' ? 'rtl' : 'ltr', align: 'start', gap: 4, margin: 8 },
    )
    el.style.top = `${p.top}px`
    el.style.left = `${p.left}px`
    el.style.maxBlockSize = `${p.maxHeight}px`
    el.scrollTop = scrolled
  }, [])
  const follow = useCallback(() => {
    if (button.current && scrolledAway(button.current)) close()
    else place()
  }, [place, close])
  useTopLayer({ open, anchor: root, panel, place, follow, close })

  useEffect(() => {
    if (!open) return
    const outside = (e: PointerEvent) => {
      if (e.target instanceof Node && root.current?.contains(e.target)) return
      close()
    }
    document.addEventListener('pointerdown', outside, true)
    return () => document.removeEventListener('pointerdown', outside, true)
  }, [open, close])

  const pointerIn = (e: ReactPointerEvent) => {
    if (e.pointerType === 'touch') return
    hovered.current = true
    clearTimeout(timer.current)
    if (open) return
    timer.current = setTimeout(() => {
      if (!shown?.held()) show()
    }, OPEN_DELAY_MS)
  }
  const pointerOut = (e: ReactPointerEvent) => {
    if (e.pointerType === 'touch') return
    hovered.current = false
    clearTimeout(timer.current)
    timer.current = setTimeout(() => {
      if (!self.current?.held()) close()
    }, CLOSE_DELAY_MS)
  }
  const focusOut = (e: ReactFocusEvent) => {
    if (!(e.relatedTarget instanceof Node) || root.current?.contains(e.relatedTarget)) return
    pinned.current = false
    if (!hovered.current) close()
  }
  const press = (e: ReactMouseEvent) => {
    if (open && (pinned.current || e.detail === 0)) return close()
    pinned.current = true
    show()
  }

  return (
    <span
      ref={root}
      role="none"
      className="ui-info-tip"
      onPointerEnter={pointerIn}
      onPointerLeave={pointerOut}
      onBlur={focusOut}
    >
      <IconButton
        ref={button}
        icon="info"
        size={size}
        label={label}
        tooltip={false}
        aria-expanded={open}
        aria-controls={id}
        onClick={press}
      />
      <section
        ref={panel}
        id={id}
        aria-label={label}
        popover="manual"
        className="ui-info-tip-panel"
        data-open={open ? '' : undefined}
        onPointerDown={() => {
          pinned.current = true
        }}
      >
        {children}
      </section>
    </span>
  )
}
