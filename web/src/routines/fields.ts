import type { Routine, RoutineNotify, ScheduleCalendar } from '../api'
import { scheduleWhen, zoneCity } from '../apps/scheduleLines'
import { type Format, t } from '../i18n'

export const WEEK = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'] as const
export const WORKDAYS = ['mon', 'tue', 'wed', 'thu', 'fri']
export const NOTIFY_MODES: readonly RoutineNotify[] = ['always', 'on_error', 'agent']
export const PROMPT_MAX = 8000
export const PRECHECK_MAX = 1000
export const HOURS_MAX = 24

export type RoutineFields = {
  title: string
  prompt: string
  precheck: string
  days: string[]
  mode: 'at' | 'every' | 'once'
  onceOn: string
  endDate: string
  at: string
  hours: number
  minutes: number
  zone: string
  model: string
  notify: RoutineNotify
}

export const modelKey = (provider: string, modelId: string, account?: string) =>
  provider ? JSON.stringify(account ? [provider, modelId, account] : [provider, modelId]) : ''

export function emptyFields(zone: string): RoutineFields {
  return {
    title: '',
    prompt: '',
    precheck: '',
    days: [...WORKDAYS],
    mode: 'at',
    onceOn: '',
    endDate: '',
    at: '08:00',
    hours: 2,
    minutes: 0,
    zone,
    model: '',
    notify: 'agent',
  }
}

const wholeHours = (minutes: number) => Math.min(HOURS_MAX, Math.max(1, Math.round(minutes / 60)))

export function fieldsFrom(routine: Routine): RoutineFields {
  const { calendar } = routine
  const every = calendar.every_minutes ?? 0
  return {
    title: routine.title,
    prompt: routine.prompt,
    precheck: routine.precheck,
    days: calendar.days && calendar.days.length > 0 ? [...calendar.days] : [...WEEK],
    mode: routine.once_on ? 'once' : every > 0 ? 'every' : 'at',
    onceOn: routine.once_on ?? '',
    endDate: routine.end_date ?? '',
    at: calendar.at ?? '08:00',
    hours: every > 0 ? wholeHours(every) : 2,
    minutes: every,
    zone: calendar.time_zone,
    model: modelKey(routine.model.provider, routine.model.model_id, routine.model.account),
    notify: NOTIFY_MODES.find((m) => m === routine.notify) ?? 'agent',
  }
}

export function bodyFrom(
  fields: RoutineFields,
): Pick<Routine, 'title' | 'prompt' | 'precheck' | 'once_on' | 'end_date' | 'calendar' | 'model' | 'notify'> {
  const days = WEEK.filter((d) => fields.days.includes(d))
  const calendar: ScheduleCalendar =
    fields.mode === 'once'
      ? { at: fields.at, time_zone: fields.zone }
      : fields.mode === 'at'
        ? { days, at: fields.at, time_zone: fields.zone }
        : { days, every_minutes: fields.minutes > 0 ? fields.minutes : fields.hours * 60, time_zone: fields.zone }
  const [provider, model_id, account] = fields.model
    ? (JSON.parse(fields.model) as [string, string, string?])
    : ['', '']
  return {
    title: fields.title.trim(),
    prompt: fields.prompt,
    precheck: fields.precheck.trim(),
    once_on: fields.mode === 'once' ? fields.onceOn : '',
    end_date: fields.mode === 'once' ? '' : fields.endDate,
    calendar,
    model: { provider, model_id, ...(account ? { account } : {}) },
    notify: fields.notify,
  }
}

export const dayIndex = (day: string) => (WEEK.indexOf(day as (typeof WEEK)[number]) + 1) % 7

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
