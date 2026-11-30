import { type DragEvent, useCallback, useEffect, useRef, useState } from 'react'
import type { Side } from './layout'
import type { Target, Verdict } from './moves'

export const TAB_TYPE = 'application/x-taskto-tab'

const EDGE = 0.25

export type Zone = Side | 'middle'
export type Hover = { group: string; at: number | 'end' | Zone; refused: boolean }

export function zoneAt(x: number, y: number, box: DOMRect, rtl: boolean): Zone {
  const across = (x - box.left) / (box.width || 1)
  const inline = rtl ? 1 - across : across
  const block = (y - box.top) / (box.height || 1)
  const distances: [number, Zone][] = [
    [inline, 'inline-start'],
    [1 - inline, 'inline-end'],
    [block, 'block-start'],
    [1 - block, 'block-end'],
  ]
  const [nearest, zone] = distances.reduce((a, b) => (b[0] < a[0] ? b : a))
  return nearest < EDGE ? zone : 'middle'
}

const targetOf = (group: string, zone: Zone): Target =>
  zone === 'middle' ? { kind: 'pane', group } : { kind: 'split', group, side: zone }

export function useTabDrag(
  check: (tab: string, target: Target) => Verdict,
  move: (tab: string, target: Target) => void,
) {
  const dragged = useRef<string | null>(null)
  const [dragging, setDragging] = useState(false)
  const [hover, setHover] = useState<Hover | null>(null)

  const clear = useCallback(() => {
    dragged.current = null
    setDragging(false)
    setHover(null)
  }, [])

  useEffect(() => {
    window.addEventListener('dragend', clear)
    window.addEventListener('drop', clear)
    return () => {
      window.removeEventListener('dragend', clear)
      window.removeEventListener('drop', clear)
    }
  }, [clear])

  const ours = (e: DragEvent) => Array.from(e.dataTransfer?.types ?? []).includes(TAB_TYPE)

  const start = (e: DragEvent, tab: string) => {
    e.dataTransfer.setData(TAB_TYPE, tab)
    e.dataTransfer.effectAllowed = 'move'
    dragged.current = tab
    setDragging(true)
  }

  const zoneOf = (e: DragEvent): Zone => {
    const pane = e.currentTarget as HTMLElement
    return zoneAt(e.clientX, e.clientY, pane.getBoundingClientRect(), getComputedStyle(pane).direction === 'rtl')
  }

  const over = (e: DragEvent, group: string, at: Hover['at'], target: Target) => {
    const tab = dragged.current
    if (tab === null || !ours(e)) return
    e.stopPropagation()
    const verdict = check(tab, target)
    const next = verdict === 'none' ? null : { group, at, refused: verdict === 'refused' }
    setHover((prev) =>
      prev?.group === next?.group && prev?.at === next?.at && prev?.refused === next?.refused ? prev : next,
    )
    if (verdict !== 'ok') return
    e.preventDefault()
    e.dataTransfer.dropEffect = 'move'
  }

  const drop = (e: DragEvent, target: Target) => {
    const tab = dragged.current
    if (tab === null || !ours(e) || e.dataTransfer.getData(TAB_TYPE) !== tab) return
    e.preventDefault()
    e.stopPropagation()
    clear()
    move(tab, target)
  }

  return {
    dragging,
    hover,
    start,
    end: clear,
    leave: (e: DragEvent) => {
      if (!(e.currentTarget as Node).contains(e.relatedTarget as Node | null)) setHover(null)
    },
    overTab: (e: DragEvent, group: string, index: number) => over(e, group, index, { kind: 'pane', group, index }),
    dropOnTab: (e: DragEvent, group: string, index: number) => drop(e, { kind: 'pane', group, index }),
    overEnd: (e: DragEvent, group: string) => over(e, group, 'end', { kind: 'pane', group }),
    dropAtEnd: (e: DragEvent, group: string) => drop(e, { kind: 'pane', group }),
    overBody: (e: DragEvent, group: string) => {
      const zone = zoneOf(e)
      over(e, group, zone, targetOf(group, zone))
    },
    dropOnBody: (e: DragEvent, group: string) => drop(e, targetOf(group, zoneOf(e))),
  }
}

export type TabDrag = ReturnType<typeof useTabDrag>
