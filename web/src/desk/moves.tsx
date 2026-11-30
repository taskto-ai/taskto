import { useCallback, useEffect, useRef, useState } from 'react'
import { useT } from '../i18n'
import { COARSE, useMediaQuery } from '../media'
import { beforeLeaving } from '../router'
import { modalOpen } from '../ui/layers'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import {
  type Change,
  focusGroup,
  type GroupNode,
  groupsOf,
  type Layout,
  moveTab,
  moveTabToSplit,
  neighbour,
  neighbourOnSide,
  type Side,
  type Step,
} from './layout'
import { type ChangeFn, type Titles, tabTitle } from './Pane'
import { tabDomId } from './TabStrip'
import { useTabDrag } from './useTabDrag'

export type Target =
  | { kind: 'pane'; group: string; index?: number }
  | { kind: 'split'; group: string; side: Side }
  | { kind: 'step'; step: Step }
  | { kind: 'edge'; side: Side }

const CROWDED = 5

const ANNOUNCE_GAP_MS = 40

export type Verdict = 'ok' | 'refused' | 'none'

const holder = (l: Layout, tab: string) => groupsOf(l).find((g) => g.tabs.some((x) => x.id === tab))

export function plan(l: Layout, tab: string, target: Target): Change {
  const from = holder(l, tab)
  switch (target.kind) {
    case 'pane':
      return moveTab(l, tab, target.group, target.index)
    case 'split':
      return moveTabToSplit(l, tab, target.group, target.side)
    case 'step': {
      const to = from && neighbour(l, from.group, target.step)
      return to ? moveTab(l, tab, to.group) : { layout: l }
    }
    case 'edge': {
      if (!from) return { layout: l, reason: 'not_found' }
      const to = neighbourOnSide(l, from.group, target.side)
      return to ? moveTab(l, tab, to.group) : moveTabToSplit(l, tab, from.group, target.side)
    }
  }
}

const shown = (g: GroupNode) => (g.tabs.find((x) => x.id === g.active) ?? g.tabs[0]).id

export function closedBy(l: Layout, tab: string, target: Target): string[] {
  const { layout, reason } = plan(l, tab, target)
  if (reason) return []
  const stays = new Set(groupsOf(layout).map((g) => `${g.group}/${shown(g)}`))
  return groupsOf(l)
    .filter((g) => !stays.has(`${g.group}/${shown(g)}`))
    .map(shown)
}

export function verdict(l: Layout, tab: string, target: Target): Verdict {
  const { layout, reason } = plan(l, tab, target)
  return reason ? 'refused' : layout === l ? 'none' : 'ok'
}

const isEditable = (el: Element) =>
  el.closest('input, textarea, select, [contenteditable]:not([contenteditable="false"])')

export function useDeskMoves({
  layout,
  change,
  titles,
  enabled,
}: {
  layout: Layout
  change: ChangeFn
  titles: Titles
  enabled: boolean
}) {
  const t = useT()
  const [said, setSaid] = useState('')
  const speaking = useRef<ReturnType<typeof setTimeout>>(undefined)
  const queued = useRef<string[]>([])
  const clearing = useRef(false)
  const clearThenSpeak = useCallback(() => {
    clearing.current = true
    setSaid('')
    speaking.current = setTimeout(() => {
      clearing.current = false
      const text = queued.current.shift()
      if (text === undefined) return
      setSaid(text)
      if (queued.current.length > 0) speaking.current = setTimeout(clearThenSpeak, ANNOUNCE_GAP_MS)
    }, ANNOUNCE_GAP_MS)
  }, [])
  const say = useCallback(
    (text: string) => {
      queued.current.push(text)
      if (clearing.current) return
      clearTimeout(speaking.current)
      clearThenSpeak()
    },
    [clearThenSpeak],
  )
  useEffect(
    () => () => {
      clearTimeout(speaking.current)
      queued.current = []
      clearing.current = false
    },
    [],
  )
  const latest = useRef({ layout, titles })
  const refocus = useRef<string | null>(null)
  latest.current = { layout, titles }

  const check = useCallback((tab: string, target: Target) => verdict(latest.current.layout, tab, target), [])

  const move = useCallback(
    (tab: string, target: Target) => {
      const now = latest.current.layout
      const result = verdict(now, tab, target)
      if (result === 'refused') return say(t('desk.dropRefused'))
      if (result === 'none') return
      const reordering = target.kind === 'pane' && holder(now, tab)?.group === target.group
      const elsewhere = reordering && now.focus !== target.group
      const go = () => {
        const done: { layout?: Layout } = {}
        change((l) => {
          const c = plan(l, tab, target)
          if (!c.reason) done.layout = c.layout
          return c
        })
        const { layout: after } = done
        const at = after ? groupsOf(after) : []
        const group = at.findIndex((g) => g.tabs.some((x) => x.id === tab))
        if (!after || group < 0) return say(t('desk.dropRefused'))
        const found = at[group].tabs.find((x) => x.id === tab)
        say(
          t('desk.moved', {
            title: found ? tabTitle(t, latest.current.titles, tab, found.path) : '',
            n: group + 1,
            count: at.length,
          }),
        )
        if (!elsewhere) refocus.current = tab
      }
      if (reordering) go()
      else
        beforeLeaving(
          go,
          () => closedBy(latest.current.layout, tab, target),
          () => [tab],
        )
    },
    [change, say, t],
  )

  const drag = useTabDrag(check, move)

  useEffect(() => {
    if (refocus.current === null) return
    document.getElementById(tabDomId(refocus.current))?.focus()
    refocus.current = null
  })

  useEffect(() => {
    if (!enabled) return
    const onKey = (e: KeyboardEvent) => {
      const el = e.target
      if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return
      if (!e.altKey || e.shiftKey || !(e.ctrlKey || e.metaKey) || modalOpen()) return
      if (!(el instanceof Element) || !el.closest('.desk-pane') || isEditable(el)) return
      const rtl = getComputedStyle(el).direction === 'rtl'
      const to = neighbour(
        latest.current.layout,
        latest.current.layout.focus,
        (e.key === 'ArrowRight') !== rtl ? 'next' : 'previous',
      )
      e.preventDefault()
      if (!to) return
      change((l) => focusGroup(l, to.group))
      document.getElementById(tabDomId(to.active))?.focus()
    }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [enabled, change])

  const live = <VisuallyHidden status>{said}</VisuallyHidden>

  const crowded = groupsOf(layout).length >= CROWDED
  const touch = useMediaQuery(COARSE)

  return { move, check, drag, live, crowded, touch }
}

export type DeskMoves = ReturnType<typeof useDeskMoves>
