import type { DraftSchedule, ScheduleCalendar } from '../api'
import { type Format, type Key, t } from '../i18n'

const WEEK = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun']
const WORKDAYS = ['mon', 'tue', 'wed', 'thu', 'fri']

export function zoneCity(zone: string): string {
  if (zone.startsWith('Etc/')) return zone
  const city = zone.split('/').pop() ?? zone
  return city.replaceAll('_', ' ')
}

function chosenDays(calendar: ScheduleCalendar): string[] {
  const days = WEEK.filter((d) => calendar.days?.includes(d))
  return days.length === WEEK.length ? [] : days
}

const isWorkdays = (days: string[]) => days.length === WORKDAYS.length && WORKDAYS.every((d) => days.includes(d))

function dayNames(days: string[], f: Pick<Format, 'list'>): string {
  return f.list(days.map((d) => t(`apps.schedule.days.${d}` as Key)))
}

export function scheduleWhen(
  calendar: ScheduleCalendar,
  f: Pick<Format, 'list' | 'wallClock'>,
  zoneName: (zone: string) => string = zoneCity,
): string {
  const zone = zoneName(calendar.time_zone)
  const days = chosenDays(calendar)
  if (calendar.at) {
    const time = f.wallClock(calendar.at)
    if (days.length === 0) return t('apps.schedule.everyDayAt', { time, zone })
    if (isWorkdays(days)) return t('apps.schedule.weekdaysAt', { time, zone })
    return t('apps.schedule.daysAt', { days: dayNames(days, f), time, zone })
  }
  const minutes = calendar.every_minutes ?? 0
  const every =
    minutes % 60 === 0
      ? t('apps.schedule.everyHours', { count: minutes / 60, zone })
      : t('apps.schedule.everyMinutes', { count: minutes, zone })
  if (days.length === 0) return every
  const on = isWorkdays(days) ? t('apps.schedule.weekdays') : t('apps.schedule.onDays', { days: dayNames(days, f) })
  return t('apps.schedule.every', { every, days: on })
}

export function scheduleLine(schedule: DraftSchedule, f: Pick<Format, 'list' | 'wallClock'>): string {
  return t('apps.builder.can.schedule', { when: scheduleWhen(schedule.calendar, f), action: schedule.action })
}

export function scheduleLines(
  schedules: Record<string, DraftSchedule> | undefined,
  f: Pick<Format, 'list' | 'wallClock'>,
): { name: string; line: string }[] {
  return Object.entries(schedules ?? {})
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([name, schedule]) => ({ name, line: scheduleLine(schedule, f) }))
}
