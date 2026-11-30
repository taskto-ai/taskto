import { createComponentImplementation } from '@a2ui/react/v0_9'
import { CommonSchemas } from '@a2ui/web_core/v0_9'
import { useEffect, useMemo, useRef, useState } from 'react'
import { z } from 'zod'
import { useFormat, useT } from '../i18n'
import { Button } from '../ui/Button'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { byDay, clockOf, inMonth, monthGrid, weekStart } from './calendarGrid'
import { type ActionDispatcher, type Item, readItems, useDispatch } from './collectionView'
import './CalendarView.css'

const DAY_PREVIEW = 3
const NARROW = 640

export const CalendarApi = {
  name: 'Calendar',
  schema: z
    .object({
      items: CommonSchemas.DynamicValue,
      date: z.string(),
      time: z.string().optional(),
      title: z.string(),
      open: z.string().optional(),
      label: CommonSchemas.DynamicString,
      accessibility: CommonSchemas.AccessibilityAttributes.optional(),
      weight: z.number().optional(),
    })
    .strict(),
}

type MonthCursor = { year: number; month: number }

function localToday(now = new Date()): MonthCursor & { ymd: string } {
  const year = now.getFullYear()
  const month = now.getMonth() + 1
  const day = now.getDate()
  const ymd = `${String(year).padStart(4, '0')}-${String(month).padStart(2, '0')}-${String(day).padStart(2, '0')}`
  return { year, month, ymd }
}

function shiftMonth(cursor: MonthCursor, by: number): MonthCursor {
  const total = cursor.year * 12 + (cursor.month - 1) + by
  const year = Math.floor(total / 12)
  return { year, month: total - year * 12 + 1 }
}

function useNarrow(ref: { current: HTMLElement | null }): boolean {
  const [narrow, setNarrow] = useState(false)
  useEffect(() => {
    const el = ref.current
    if (!el) return
    const apply = (width: number) => setNarrow(width > 0 && width <= NARROW)
    if (typeof ResizeObserver === 'undefined') {
      if (typeof window.matchMedia !== 'function') return
      const query = window.matchMedia('(max-width: 40rem)')
      apply(query.matches ? NARROW : NARROW + 1)
      const onChange = () => apply(query.matches ? NARROW : NARROW + 1)
      query.addEventListener('change', onChange)
      return () => query.removeEventListener('change', onChange)
    }
    const observer = new ResizeObserver((entries) => apply(entries[0]?.contentRect.width ?? 0))
    observer.observe(el)
    return () => observer.disconnect()
  }, [ref])
  return narrow
}

function CalendarView({
  items,
  dateField,
  timeField,
  titleField,
  open,
  label,
  context,
}: {
  items: unknown
  dateField: string
  timeField: string | undefined
  titleField: string
  open: string | undefined
  label: string
  context: ActionDispatcher
}) {
  const t = useT()
  const f = useFormat()
  const dispatch = useDispatch(context)
  const root = useRef<HTMLDivElement>(null)
  const narrow = useNarrow(root)
  const [cursor, setCursor] = useState<MonthCursor>(() => localToday())
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(() => new Set())
  const today = localToday()
  const rows = useMemo(() => readItems(items), [items])
  const days = useMemo(() => byDay(rows, dateField, timeField), [rows, dateField, timeField])
  const undated = rows.length - Object.values(days).reduce((sum, list) => sum + list.length, 0)
  const titleOf = (item: Item) => {
    const label = item._labels?.[titleField]
    if (typeof label === 'string' && label !== '') return label
    const value = item[titleField]
    if (typeof value === 'number') return f.number(value)
    if (value === undefined || value === null || value === '') return String(item.id)
    return String(value)
  }
  const collator = useMemo(() => new Intl.Collator(f.locale, { numeric: true }), [f.locale])
  const ordered = (list: readonly Item[]) =>
    [...list].sort(
      (a, b) =>
        clockOf(a, timeField).localeCompare(clockOf(b, timeField)) ||
        collator.compare(titleOf(a), titleOf(b)) ||
        a.id - b.id,
    )
  const firstDay = weekStart(f.locale)
  const weeks = monthGrid(cursor.year, cursor.month, firstDay)
  const weekday = (column: number) => f.weekdayShort((firstDay + column) % 7)
  const monthDays = weeks
    .flat()
    .filter((day) => inMonth(day, cursor.year, cursor.month) && (days[day]?.length ?? 0) > 0)

  const events = (day: string) => {
    const list = ordered(days[day] ?? [])
    const shown = expanded.has(day) ? list : list.slice(0, DAY_PREVIEW)
    const rest = list.length - shown.length
    return (
      <>
        <ul className="ui-app-calendar-events">
          {shown.map((item) => {
            const title = titleOf(item)
            const time = clockOf(item, timeField)
            return (
              <li key={item.id} className="ui-app-calendar-event">
                {time !== '' && <span className="ui-app-calendar-time">{time}</span>}
                {open !== undefined && item.id > 0 ? (
                  <Button variant="ghost" size="sm" onClick={() => dispatch(open, { id: item.id })}>
                    {title}
                  </Button>
                ) : (
                  <span>{title}</span>
                )}
              </li>
            )
          })}
        </ul>
        {rest > 0 && (
          <Button variant="ghost" size="sm" onClick={() => setExpanded((current) => new Set(current).add(day))}>
            {t('apps.calendar.more', { count: rest })}
          </Button>
        )}
      </>
    )
  }

  return (
    <div className="ui-app-calendar" ref={root}>
      <div className="ui-app-calendar-toolbar">
        <p className="ui-app-calendar-month" aria-live="polite">
          {f.monthYear(cursor.year, cursor.month)}
        </p>
        <div className="ui-app-calendar-nav">
          <Button variant="secondary" size="sm" onClick={() => setCursor(shiftMonth(cursor, -1))}>
            {t('apps.calendar.prev')}
          </Button>
          <Button variant="secondary" size="sm" onClick={() => setCursor(today)}>
            {t('apps.calendar.today')}
          </Button>
          <Button variant="secondary" size="sm" onClick={() => setCursor(shiftMonth(cursor, 1))}>
            {t('apps.calendar.next')}
          </Button>
        </div>
      </div>
      {narrow ? (
        <section aria-label={label}>
          {monthDays.length === 0 ? (
            <p className="ui-app-calendar-note">{t('apps.calendar.empty')}</p>
          ) : (
            <ul className="ui-app-calendar-agenda">
              {monthDays.map((day) => (
                <li key={day}>
                  <p className="ui-app-calendar-month">{f.calendarDate(day)}</p>
                  {events(day)}
                </li>
              ))}
            </ul>
          )}
        </section>
      ) : (
        <table className="ui-app-calendar-table">
          <caption>
            <VisuallyHidden>{label}</VisuallyHidden>
          </caption>
          <thead>
            <tr>
              {weeks[0].map((_, column) => {
                const name = weekday(column)
                return (
                  <th key={name} scope="col" className="ui-app-calendar-weekday">
                    {name}
                  </th>
                )
              })}
            </tr>
          </thead>
          <tbody>
            {weeks.map((week) => (
              <tr key={week[0]}>
                {week.map((day) => {
                  const outside = !inMonth(day, cursor.year, cursor.month)
                  const number = Number(day.slice(-2))
                  return (
                    <td
                      key={day}
                      className={
                        outside ? 'ui-app-calendar-outside' : day === today.ymd ? 'ui-app-calendar-today' : undefined
                      }
                    >
                      <span className="ui-app-calendar-daynum">{f.number(number)}</span>
                      {!outside && (days[day]?.length ?? 0) > 0 && events(day)}
                    </td>
                  )
                })}
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {monthDays.length === 0 && !narrow && <p className="ui-app-calendar-note">{t('apps.calendar.empty')}</p>}
      {undated > 0 && (
        <p className="ui-app-calendar-note" role="status">
          {t('apps.calendar.undated', { count: undated })}
        </p>
      )}
    </div>
  )
}

export const CalendarComponent = createComponentImplementation(CalendarApi, ({ props, context }) => (
  <CalendarView
    items={props.items}
    dateField={props.date}
    timeField={props.time}
    titleField={props.title}
    open={props.open}
    label={props.label}
    context={context}
  />
))
