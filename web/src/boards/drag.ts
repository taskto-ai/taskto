import { type DragEvent, useEffect, useState } from 'react'
import { ApiError, api, type Card, errorText } from '../api'
import { useT } from '../i18n'
import { dropPosition } from './move'

export function useCardDrag({
  url,
  cards,
  onMoved,
  onError,
  reload,
}: {
  url: string
  cards: Card[] | undefined
  onMoved: (c: Card, place: MovedTo) => void
  onError: (error: string | null) => void
  reload: () => void
}) {
  const [dragged, setDragged] = useState<Card | null>(null)
  const [over, setOver] = useState<Card['column'] | null>(null)
  const [mark, setMark] = useState<DropMark | null>(null)
  const t = useT()

  useEffect(() => {
    if (!dragged) return
    const cancel = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return
      e.stopPropagation()
      e.preventDefault()
      setDragged(null)
      setOver(null)
      setMark(null)
    }
    window.addEventListener('keydown', cancel, true)
    return () => window.removeEventListener('keydown', cancel, true)
  }, [dragged])

  const markAt = (c: Card, column: Card['column'], before: Card | undefined): DropMark | null =>
    dropPosition(cards ?? [], c, column, before) === null ? null : { column, before: before?.id ?? null }

  const move = async (c: Card, column: Card['column'], before?: Card): Promise<boolean> => {
    const position = dropPosition(cards ?? [], c, column, before)
    if (position === null) return false
    onError(null)
    try {
      const updated = await api<Card>(`${url}/${c.id}/move`, {
        method: 'POST',
        body: { version: c.version, column, ...(before ? { position } : {}) },
      })
      onMoved(updated, { before, position })
    } catch (err) {
      onError(
        err instanceof ApiError && err.status === 409 ? t('boards.cardMoved', { title: c.title }) : errorText(err),
      )
    }
    reload()
    return true
  }

  const drop = async (e: DragEvent, column: Card['column'], under?: Card) => {
    e.preventDefault()
    e.stopPropagation()
    const c = dragged
    setDragged(null)
    setOver(null)
    setMark(null)
    if (!c) return
    await move(c, column, cardBefore(e, column, cards ?? [], under))
  }
  const dragOver = (e: DragEvent, column: Card['column']) => {
    if (!dragged) return
    e.preventDefault()
    if (e.dataTransfer) e.dataTransfer.dropEffect = 'move'
    setOver(column)
    const next = markAt(dragged, column, cardBefore(e, column, cards ?? []))
    setMark((prev) => (prev?.column === next?.column && prev?.before === next?.before ? prev : next))
  }
  const leave = (e: DragEvent) => {
    const next = e.relatedTarget
    if (next instanceof Node && e.currentTarget.contains(next)) return
    setOver(null)
    setMark(null)
  }
  const start = (e: DragEvent, c: Card) => {
    e.dataTransfer?.setData('text/plain', c.title)
    if (e.dataTransfer) e.dataTransfer.effectAllowed = 'move'
    setDragged(c)
  }
  const end = () => {
    setDragged(null)
    setOver(null)
    setMark(null)
  }
  return { dragged, over, mark, drop, dragOver, leave, start, end, move }
}

export type DropMark = { column: Card['column']; before: number | null }

export function landing(
  mark: DropMark | null,
  column: Card['column'],
  card: Card,
  shown: Card[],
): 'before' | 'after' | undefined {
  if (mark?.column !== column) return undefined
  if (mark.before === card.id) return 'before'
  if (mark.before === null && shown[shown.length - 1]?.id === card.id) return 'after'
  return undefined
}

function cardBefore(e: DragEvent, column: Card['column'], cards: Card[], under?: Card): Card | undefined {
  const section = e.currentTarget instanceof HTMLElement ? e.currentTarget.closest('section') : null
  if (!section) return under
  const candidates: { box: DOMRect; card: Card }[] = []
  let underIsDragged = false
  for (const li of section.querySelectorAll<HTMLElement>('li.ui-board-card')) {
    const id = Number(li.querySelector<HTMLElement>('[data-card-open]')?.dataset.cardOpen)
    const card = cards.find((c) => c.id === id && c.column === column)
    if (li.dataset.dragged && card?.id === under?.id) underIsDragged = true
    const box = li.getBoundingClientRect()
    if (card && !li.dataset.dragged && box.height > 0) candidates.push({ box, card })
  }
  const above = (box: DOMRect) => e.clientY <= box.top + box.height / 2
  if (under) {
    const i = candidates.findIndex((x) => x.card.id === under.id)
    if (i < 0) return underIsDragged ? candidates.find((x) => above(x.box))?.card : under
    return above(candidates[i].box) ? under : candidates[i + 1]?.card
  }
  return candidates.find((x) => above(x.box))?.card
}

export type CardDrag = ReturnType<typeof useCardDrag>

export type MovedTo = { before?: Card; position: number }
