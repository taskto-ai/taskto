import type { Routine } from '../api'
import { scheduleWhen, zoneCity } from '../apps/scheduleLines'
import { type Format, t } from '../i18n'

export function routineWhen(
  { calendar, once_on, end_date }: Pick<Routine, 'calendar' | 'once_on' | 'end_date'>,
  f: Format,
  zoneName: (zone: string) => string = zoneCity,
): string {
  if (once_on && calendar.at) {
    return t('routines.onceAt', {
      date: f.calendarDate(once_on),
      time: f.wallClock(calendar.at),
      zone: zoneName(calendar.time_zone),
    })
  }
  const when = scheduleWhen(calendar, f, zoneName)
  return end_date ? t('routines.through', { when, date: f.calendarDate(end_date) }) : when
}
