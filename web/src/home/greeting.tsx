import { useEffect, useState } from 'react'
import { useFormat, useT } from '../i18n'

type PartOfDay = 'morning' | 'afternoon' | 'evening'

export function partOfDay(hour: number): PartOfDay {
  if (hour >= 5 && hour < 12) return 'morning'
  return hour >= 12 && hour < 18 ? 'afternoon' : 'evening'
}

export const firstName = (name: string) => name.trim().split(/\s+/)[0]

function useHour(): Date {
  const [now, setNow] = useState(() => new Date())
  useEffect(() => {
    const next = new Date(now)
    next.setHours(now.getHours() + 1, 0, 0, 0)
    const timer = setTimeout(() => setNow(new Date()), Math.max(0, next.getTime() - Date.now()))
    return () => clearTimeout(timer)
  }, [now])
  return now
}

export function useGreeting(name = ''): string {
  const t = useT()
  const part = partOfDay(useHour().getHours())
  const first = firstName(name)
  return first ? t(`home.greeting.${part}`, { name: first }) : t(`home.greeting.${part}Plain`)
}

export function HomeDate() {
  const f = useFormat()
  const today = useHour()
  return (
    <time dateTime={today.toISOString()}>
      {new Intl.DateTimeFormat(f.locale, { weekday: 'long', month: 'long', day: 'numeric' }).format(today)}
    </time>
  )
}

export function ShortDate({ at }: { at: string }) {
  const f = useFormat()
  const date = new Date(at)
  const now = new Date()
  const today = date.toDateString() === now.toDateString()
  const parts: Intl.DateTimeFormatOptions = today
    ? { timeStyle: 'short' }
    : { month: 'short', day: 'numeric', ...(date.getFullYear() !== now.getFullYear() && { year: 'numeric' }) }
  return (
    <time dateTime={at} title={f.dateTime(at)}>
      {new Intl.DateTimeFormat(f.locale, parts).format(date)}
    </time>
  )
}
