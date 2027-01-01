import { type CSSProperties, type ReactNode, useCallback, useEffect, useRef, useState } from 'react'
import { api, type Card, forAccount, type Space } from '../api'
import { placeholders } from '../byPlace'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { sameLogin, sessionUser } from '../session'
import { Button } from '../ui/Button'
import { focusables } from '../ui/layers'
import { Notice } from '../ui/Notice'
import { Skeleton } from '../ui/Skeleton'
import { moreFrom, useOverflows } from '../ui/useOverflows'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import '../ui/ScrollCue.css'
import { ArchivedCards } from './ArchivedCards'
import { BoardColumn } from './BoardColumn'
import { BoardFilters } from './BoardFilters'
import type { CardsView } from './BoardsHeader'
import { CardView } from './CardView'
import { COLUMN_LABELS, COLUMNS } from './columns'
import { type MovedTo, useCardDrag } from './drag'
import { useToday } from './due'
import { boardFilter } from './filters'
import { focusLost } from './focus'

function readArchived(url: string, account = sessionUser()): Promise<Card[]> {
  const same = sameLogin()
  const headers = account === null ? undefined : forAccount(account)
  return api<{ cards: Card[] }>(`${url}?column=archived`, { headers }).then((r) =>
    same() ? r.cards : readArchived(url, account),
  )
}

export function BoardView({
  url,
  workspace,
  space,
  canWrite,
  recheckAccess,
  openCard,
  header,
  notices,
}: {
  url: string
  workspace: number
  space: Space
  canWrite: boolean
  recheckAccess: () => void
  openCard?: number
  header: (filters?: ReactNode, add?: ReactNode, cards?: CardsView) => ReactNode
  notices?: ReactNode
}) {
  const cards = useLoad(() => api<{ cards: Card[] }>(url).then((r) => r.cards), [url])
  const [showArchived, setShowArchived] = useState(false)
  const archivedCards = useLoad(() => (showArchived ? readArchived(url) : Promise.resolve([])), [url, showArchived])
  const reloadCards = cards.reload
  const reloadArchived = archivedCards.reload
  const archivedShown = useRef(showArchived)
  archivedShown.current = showArchived
  const reloadAll = useCallback(() => {
    reloadCards()
    if (archivedShown.current) reloadArchived()
  }, [reloadCards, reloadArchived])
  const visible = showArchived ? archivedCards.data : cards.data
  const refreshing = (showArchived ? archivedCards.loading : cards.loading) ?? false
  const [open, setOpen] = useState<number | null>(openCard ?? null)
  const [moved, setMoved] = useState<Card | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [said, setSaid] = useState({ text: '', n: 0 })
  const [adding, setAdding] = useState<Card['column'] | null>(null)
  const focusCard = useRef<{ id: number; afterClose: boolean } | null>(null)
  const openColumn = useRef<Card['column'] | null>(null)
  const leave = useRef<(() => Promise<boolean>) | null>(null)
  const root = useRef<HTMLDivElement>(null)
  const t = useT()
  const movedText = (c: Card, place: MovedTo) => {
    const column = t(COLUMN_LABELS[c.column])
    if (!place.before) return t('boards.movedBottom', { title: c.title, column })
    if (place.position === 0) return t('boards.movedTop', { title: c.title, column })
    return t('boards.movedBefore', { title: c.title, before: place.before.title, column })
  }
  const drag = useCardDrag({
    url,
    cards: cards.data,
    onMoved: (updated, place) => {
      if (updated.id === open) setMoved(updated)
      focusCard.current = { id: updated.id, afterClose: false }
      setSaid((was) => ({ text: movedText(updated, place), n: was.n + 1 }))
    },
    onError: setError,
    reload: reloadAll,
  })
  const [label, setLabel] = useState('')
  const [overdueOnly, setOverdueOnly] = useState(false)
  const today = useToday()
  const f = useFormat()

  const show = async (id: number) => {
    if (open !== null && open !== id && leave.current && !(await leave.current())) return
    setOpen(id)
  }

  useEffect(() => {
    const wanted = focusCard.current
    if (wanted === null || !visible || (wanted.afterClose && open === wanted.id)) return
    const id = wanted.id
    const here = root.current
    if (!here) return
    const button = here.querySelector<HTMLElement>(`[data-card-open="${id}"]`)
    if (button) {
      if (!refreshing) focusCard.current = null
      if (focusLost()) button.focus()
      return
    }
    if (open === id || visible.some((c) => c.id === id)) return
    focusCard.current = null
    if (!focusLost()) return
    const column = here.querySelector(`[data-column="${openColumn.current}"]`)
    const board = here.querySelector('.ui-board-columns')
    const toggle = here.querySelector<HTMLElement>('[data-archived-toggle]')
    ;((column && focusables(column)[0]) ?? (board && focusables(board)[0]) ?? toggle)?.focus()
  }, [visible, open, refreshing])

  const backToBoard = useRef(false)
  useEffect(() => {
    if (!backToBoard.current || showArchived) return
    backToBoard.current = false
    root.current?.querySelector<HTMLElement>('[data-archived-toggle]')?.focus()
  }, [showArchived])

  const shownTile = useRef<number | null>(null)
  useEffect(() => {
    if (open === null) {
      shownTile.current = null
      return
    }
    if (shownTile.current === open || !visible) return
    const tile = root.current?.querySelector(`[data-card-open="${open}"]`)
    if (!tile) return
    shownTile.current = open
    tile.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
  }, [open, visible])

  const [columns, setColumns] = useState<HTMLElement | null>(null)
  const more = moreFrom(useOverflows(columns))
  useEffect(() => {
    if (!columns) return
    const onFocus = (e: FocusEvent) => {
      if (!(e.target instanceof HTMLElement)) return
      const box = columns.getBoundingClientRect()
      const here = e.target.getBoundingClientRect()
      if (here.left < box.left || here.right > box.right)
        e.target.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
    }
    columns.addEventListener('focusin', onFocus)
    return () => columns.removeEventListener('focusin', onFocus)
  }, [columns])

  if (cards.error && !cards.data)
    return (
      <div className="ui-board">
        {header()}
        {notices}
        <Notice tone="danger">{cards.error}</Notice>
      </div>
    )
  const addButton = canWrite && (
    <Button
      variant="primary"
      icon="plus"
      aria-label={t('boards.addCard')}
      className="ui-board-add-card"
      onClick={() => setAdding(COLUMNS[0].id)}
    >
      {t('boards.addCard')}
    </Button>
  )
  if (!cards.data)
    return (
      <div ref={root} className="ui-board">
        {header(undefined, addButton)}
        {notices}
        <BoardSkeleton />
      </div>
    )

  const { allLabels, filtering, shown, filterable } = boardFilter(cards.data, label, overdueOnly, today)
  const all = cards.data
  const lanes = COLUMNS.map((column) => ({ column, cards: all.filter((c) => c.column === column.id && shown(c)) }))
  if (open !== null) openColumn.current = all.find((c) => c.id === open)?.column ?? openColumn.current

  return (
    <div ref={root} className="ui-board" data-drawer={open !== null || undefined}>
      {header(
        filterable && !showArchived && (
          <BoardFilters
            boardRoot={root}
            labels={allLabels}
            label={label}
            onLabel={setLabel}
            overdueOnly={overdueOnly}
            onOverdueOnly={setOverdueOnly}
          />
        ),
        showArchived ? (
          <Button
            icon="back"
            onClick={() => {
              backToBoard.current = true
              setShowArchived(false)
            }}
          >
            {t('boards.backToBoard')}
          </Button>
        ) : (
          addButton
        ),
        { archived: showArchived, onArchived: setShowArchived },
      )}
      {notices}
      {error && <Notice tone="danger">{error}</Notice>}
      <div role="status" className="ui-board-said">
        <VisuallyHidden key={said.n}>{said.text}</VisuallyHidden>
      </div>
      {showArchived ? (
        <div className="ui-board-columns ui-board-archive" style={{ '--board-columns': 1 } as CSSProperties}>
          <ArchivedCards cards={archivedCards} open={open} onOpen={show} />
        </div>
      ) : (
        <>
          <nav className="ui-board-column-nav" aria-label={t('boards.columnNavigation')}>
            {lanes.map(({ column: col, cards }) => (
              <Button
                key={col.id}
                variant="ghost"
                onClick={() => {
                  const target = columns?.querySelector(`[data-column="${col.id}"]`)
                  if (!columns || !target) return
                  const track = columns.getBoundingClientRect()
                  const lane = target.getBoundingClientRect()
                  const offset =
                    getComputedStyle(columns).direction === 'rtl' ? lane.right - track.right : lane.left - track.left
                  columns.scrollBy({ left: offset })
                }}
              >
                {t(col.label)} <span className="ui-board-count">{f.number(cards.length)}</span>
              </Button>
            ))}
          </nav>
          <section
            ref={setColumns}
            className="ui-board-columns ui-scroll-cue"
            data-more={more}
            aria-label={t('boards.columnsRegion')}
            tabIndex={more ? 0 : undefined}
            style={{ '--board-columns': COLUMNS.length } as CSSProperties}
          >
            {lanes.map(({ column: col, cards: inColumn }) => (
              <BoardColumn
                key={col.id}
                column={col}
                cards={inColumn}
                all={all}
                url={url}
                canWrite={canWrite}
                open={open}
                filtering={filtering}
                today={today}
                f={f}
                drag={drag}
                adding={adding === col.id}
                onAdding={(on) => setAdding(on ? col.id : null)}
                onOpen={show}
                onAdded={(c) => {
                  setAdding((now) => (now === col.id ? null : now))
                  cards.reload()
                  void show(c.id)
                }}
              />
            ))}
          </section>
        </>
      )}
      {open && (
        <CardView
          key={open}
          url={`${url}/${open}`}
          workspace={workspace}
          space={space}
          board={all}
          canWrite={canWrite}
          recheckAccess={recheckAccess}
          moved={moved?.id === open ? moved : null}
          onChanged={reloadAll}
          boardRoot={root}
          onClose={() => {
            focusCard.current = { id: open, afterClose: true }
            setOpen(null)
          }}
          leave={leave}
        />
      )}
    </div>
  )
}

export function BoardSkeleton() {
  const t = useT()
  return (
    <>
      <div className="ui-board-column-nav" aria-hidden="true">
        <span className="ui-board-column-nav-wait" />
      </div>
      <div className="ui-board-columns" aria-busy="true" style={{ '--board-columns': COLUMNS.length } as CSSProperties}>
        <VisuallyHidden>{t('app.loading')}</VisuallyHidden>
        {COLUMNS.map((col, i) => (
          <div key={col.id} className="ui-board-column">
            <div className="ui-board-column-head">
              <Skeleton width="45%" />
            </div>
            <div className="ui-board-cards">
              {placeholders(3 - (i % 2)).map(({ key, place: n }) => (
                <Skeleton key={key} shape="block" height={n === 0 ? '72px' : '48px'} />
              ))}
            </div>
          </div>
        ))}
      </div>
    </>
  )
}
