import { expect, test } from 'vitest'
import type { DraftSchedule } from '../api'
import { scheduleLine, scheduleLines, scheduleWhen, zoneCity } from './scheduleLines'

const f = { list: (items: readonly string[]) => items.join(' and '), wallClock: (time: string) => time }

const at = (days: string[] | undefined, time = '09:00', zone = 'Europe/Lisbon') => ({
  days,
  at: time,
  time_zone: zone,
})

test('Monday to Friday is said as every weekday, with the zone’s city', () => {
  expect(scheduleWhen(at(['mon', 'tue', 'wed', 'thu', 'fri']), f)).toBe('Every weekday at 09:00 (Lisbon)')
  expect(scheduleWhen(at(['fri', 'thu', 'wed', 'tue', 'mon']), f)).toBe('Every weekday at 09:00 (Lisbon)')
})

test('no days, or all seven, is every day', () => {
  expect(scheduleWhen(at(undefined), f)).toBe('Every day at 09:00 (Lisbon)')
  expect(scheduleWhen(at(['sun', 'mon', 'tue', 'wed', 'thu', 'fri', 'sat']), f)).toBe('Every day at 09:00 (Lisbon)')
})

test('one day, or a few, are named in week order', () => {
  expect(scheduleWhen(at(['mon']), f)).toBe('On Mondays at 09:00 (Lisbon)')
  expect(scheduleWhen(at(['fri', 'mon', 'wed'], '18:30', 'America/Sao_Paulo'), f)).toBe(
    'On Mondays and Wednesdays and Fridays at 18:30 (Sao Paulo)',
  )
})

test('an interval is said in hours when it is whole hours, and in minutes otherwise', () => {
  expect(scheduleWhen({ every_minutes: 120, time_zone: 'UTC' }, f)).toBe('Every 2 hours (UTC)')
  expect(scheduleWhen({ every_minutes: 60, time_zone: 'UTC' }, f)).toBe('Every hour (UTC)')
  expect(scheduleWhen({ every_minutes: 90, time_zone: 'Europe/Lisbon' }, f)).toBe('Every 90 minutes (Lisbon)')
})

test('an interval kept to some days says which', () => {
  expect(scheduleWhen({ every_minutes: 120, days: ['mon', 'tue', 'wed', 'thu', 'fri'], time_zone: 'UTC' }, f)).toBe(
    'Every 2 hours (UTC), on weekdays',
  )
  expect(scheduleWhen({ every_minutes: 120, days: ['sat', 'sun'], time_zone: 'UTC' }, f)).toBe(
    'Every 2 hours (UTC), on Saturdays and Sundays',
  )
})

test('the zone’s city drops the region and the underscores', () => {
  expect(zoneCity('America/Argentina/Buenos_Aires')).toBe('Buenos Aires')
  expect(zoneCity('UTC')).toBe('UTC')
})

test('a draft’s schedules become lines in the order of their names', () => {
  const schedules: Record<string, DraftSchedule> = {
    b_evening: { action: 'add_note', calendar: at(['fri'], '18:00') },
    a_morning: { action: 'add_checkin', calendar: at(['mon', 'tue', 'wed', 'thu', 'fri']) },
  }
  expect(scheduleLine(schedules.a_morning, f)).toBe('Every weekday at 09:00 (Lisbon): runs the “add_checkin” action.')
  expect(scheduleLines(schedules, f)).toEqual([
    { name: 'a_morning', line: 'Every weekday at 09:00 (Lisbon): runs the “add_checkin” action.' },
    { name: 'b_evening', line: 'On Fridays at 18:00 (Lisbon): runs the “add_note” action.' },
  ])
  expect(scheduleLines(undefined, f)).toEqual([])
})

test('a fixed-offset zone keeps its full name, so Etc/GMT+5 is not read as GMT+5', () => {
  expect(zoneCity('Etc/GMT+5')).toBe('Etc/GMT+5')
  expect(scheduleWhen(at(undefined, '08:00', 'Etc/GMT+5'), f)).toBe('Every day at 08:00 (Etc/GMT+5)')
})

test('a caller can name the zone its own way', () => {
  expect(scheduleWhen(at(['mon'], '08:00', 'America/Sao_Paulo'), f, (zone) => zone)).toBe(
    'On Mondays at 08:00 (America/Sao_Paulo)',
  )
})
