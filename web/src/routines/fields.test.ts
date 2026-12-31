import { expect, test } from 'vitest'
import type { Routine } from '../api'
import { bodyFrom, emptyFields, fieldsFrom, modelKey } from './fields'

const saved = (over: Partial<Routine>): Routine => ({
  id: 1,
  workspace_id: 1,
  version: 1,
  title: 'T',
  prompt: 'P',
  precheck: '',
  calendar: { days: ['sat'], every_minutes: 120, time_zone: 'UTC' },
  model: { provider: 'p', model_id: 'm' },
  notify: 'on_error',
  paused_at: null,
  paused_reason: '',
  next_run_at: null,
  last_run: null,
  last_check: null,
  created_at: '',
  updated_at: '',
  ...over,
})

test('a new routine starts on weekdays at eight, in the given zone, on the default model', () => {
  const body = bodyFrom({ ...emptyFields('Europe/Lisbon'), title: ' Digest ', prompt: 'Go' })
  expect(body).toEqual({
    title: 'Digest',
    once_on: '',
    end_date: '',
    prompt: 'Go',
    precheck: '',
    calendar: { days: ['mon', 'tue', 'wed', 'thu', 'fri'], at: '08:00', time_zone: 'Europe/Lisbon' },
    model: { provider: '', model_id: '' },
    notify: 'agent',
  })
})

test('a saved routine fills the form and sends back the same calendar', () => {
  const fields = fieldsFrom(saved({}))
  expect(fields).toMatchObject({
    mode: 'every',
    hours: 2,
    days: ['sat'],
    model: modelKey('p', 'm'),
    notify: 'on_error',
  })
  expect(bodyFrom(fields)).toMatchObject({
    calendar: { days: ['sat'], every_minutes: 120, time_zone: 'UTC' },
    model: { provider: 'p', model_id: 'm' },
  })
})

test('a calendar with no days is every day', () => {
  expect(fieldsFrom(saved({ calendar: { at: '07:30', time_zone: 'UTC' } })).days).toHaveLength(7)
})

test('an interval that is not whole hours is sent back exactly when the hours are left alone', () => {
  const fields = fieldsFrom(saved({ title: 'Renamed', calendar: { every_minutes: 90, time_zone: 'UTC' } }))
  expect(bodyFrom(fields).calendar).toEqual({ days: [...fields.days], every_minutes: 90, time_zone: 'UTC' })
  expect(bodyFrom({ ...fields, hours: 3, minutes: 0 }).calendar).toMatchObject({ every_minutes: 180 })
})

test('editing a routine preserves the exact selected account and switching to automatic drops it', () => {
  const model = { provider: 'cli-codex', model_id: 'default', account: 'codex-2.81' }
  const fields = fieldsFrom(saved({ model }))
  expect(bodyFrom(fields).model).toEqual(model)
  expect(bodyFrom({ ...fields, model: '' }).model).toEqual({ provider: '', model_id: '' })
})

test('changing a one-time date keeps the selected coding account and wall time', () => {
  const model = { provider: 'cli-codex', model_id: 'default', account: 'codex-2.81' }
  const calendar = { at: '09:00', time_zone: 'Europe/Lisbon' }
  const fields = fieldsFrom(saved({ model, calendar, once_on: '2027-01-08' }))
  expect(bodyFrom({ ...fields, onceOn: '2027-01-09' })).toMatchObject({
    model,
    calendar,
    once_on: '2027-01-09',
    end_date: '',
  })
})
