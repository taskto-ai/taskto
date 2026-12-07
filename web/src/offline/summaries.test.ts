import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { answerChange, viewOf } from './local'
import type { Download, OutboxItem } from './store'

beforeEach(() => vi.stubEnv('TZ', 'UTC'))

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllEnvs()
})

function download(items: Record<string, unknown>[]): Download {
  return {
    definition: {
      definition_version: 2,
      requires: [],
      collection: { fields: [] },
      actions: {},
      summaries: {
        month: { kind: 'sum', field: 'amount', month_of: 'spent_on' },
        all: { kind: 'sum', field: 'amount' },
        open: { kind: 'count', where: { field: 'status', op: 'eq', value: 'out' } },
      },
    },
    messages: [
      { version: 'v0.9', createSurface: { surfaceId: 'app-1' } },
      { version: 'v0.9', updateDataModel: { surfaceId: 'app-1', path: '/', value: { items } } },
    ],
    operations: {},
  } as unknown as Download
}

test('a monthly summary offline leaves out a row whose date does not exist, as the server does', () => {
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-04-15T12:00:00Z'))
  const items = [
    { id: 1, amount: 10, spent_on: '2026-04-30' },
    { id: 2, amount: 5, spent_on: '2026-04-31' },
    { id: 3, amount: 2, spent_on: '2026-04-00' },
  ]
  const [, data] = viewOf(download(items), []) as { updateDataModel: { value: Record<string, string> } }[]
  expect(data.updateDataModel.value.month).toBe('10.00')
})

test('a monthly summary offline counts the rows dated in the current month, as the server does', () => {
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-11-23T12:00:00Z'))
  const items = [
    { id: 1, amount: 10, spent_on: '2026-11-02', status: 'out' },
    { id: 2, amount: 5, spent_on: '2026-10-31', status: 'back' },
    { id: 3, amount: 2.5, spent_on: '2026-11-30' },
    { id: 4, amount: 100, spent_on: '2025-11-15' },
  ]
  const [, data] = viewOf(download(items), []) as { updateDataModel: { value: Record<string, string> } }[]
  expect(data.updateDataModel.value.month).toBe('12.50')
  expect(data.updateDataModel.value.all).toBe('117.50')
  expect(data.updateDataModel.value.open).toBe('1')
})

test('a queued insert the server will refuse is neither drawn nor counted offline', () => {
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-02-15T12:00:00Z'))
  const d = download([{ id: 1, amount: 10, spent_on: '2026-02-02' }])
  d.definition.collection.fields = [
    { name: 'amount', type: 'number' },
    { name: 'spent_on', type: 'date' },
  ] as Download['definition']['collection']['fields']
  d.definition.summaries = { count: { kind: 'count' }, all: { kind: 'sum', field: 'amount' } }
  d.definition.actions = { add: {} } as unknown as Download['definition']['actions']
  const queued = (seq: number, spent_on: string) =>
    ({
      id: `q${seq}`,
      seq,
      operation: `op${seq}`,
      kind: 'insert',
      record: { id: -seq, revision: null },
      action: { name: 'add', context: { amount: 15, spent_on } },
    }) as unknown as OutboxItem
  const [, data] = viewOf(d, [queued(1, '2026-02-30'), queued(2, '2026-02-10')]) as {
    updateDataModel: { value: { items: { id: number }[]; count: string; all: string } }
  }[]
  expect(data.updateDataModel.value.items.map((i) => i.id)).toEqual([1, -2])
  expect(data.updateDataModel.value.count).toBe('2')
  expect(data.updateDataModel.value.all).toBe('25.00')
})

test('a daily summary offline counts only today', () => {
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-11-23T12:00:00Z'))
  const d = download([
    { spent_on: '2026-11-23', amount: 3 },
    { spent_on: '2026-11-22', amount: 4 },
  ])
  d.definition.summaries = { today: { kind: 'sum', field: 'amount', day_of: 'spent_on' } }
  const [, data] = viewOf(d, []) as { updateDataModel: { value: Record<string, string> } }[]
  expect(data.updateDataModel.value.today).toBe('3.00')
})

test('an offline list uses the day on load and when an action refreshes the rows', () => {
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-11-22T22:15:00-05:00'))
  const today = { id: 1, spent_on: '2026-11-23' }
  const yesterday = { id: 2, spent_on: '2026-11-22' }
  const d = download([today, yesterday])
  d.definition.items_day_of = 'spent_on'
  d.definition.screens = [{ name: 'root' }]
  const [, data] = viewOf(d, []) as { updateDataModel: { value: Record<string, unknown> } }[]
  expect(data.updateDataModel.value._items_today).toEqual([today])
  expect(data.updateDataModel.value.items).toEqual([today, yesterday])
  expect(answerChange(d, [], 'save', 'update', 1)).toContainEqual({
    version: 'v0.9',
    updateDataModel: { surfaceId: 'app-1', path: '/_items_today', value: [today] },
  })
})

const reports = (rows: Record<string, unknown>[]): Download => {
  const d = download(rows)
  d.definition.collection.fields = [{ name: 'day', type: 'date' }] as Download['definition']['collection']['fields']
  d.definition.summaries = { reports_today: { kind: 'count', day_of: 'day' } }
  d.definition.items_day_of = 'day'
  d.definition.series = { reports_by_day: { kind: 'count', group_by: 'day', bucket: 'day', last: 3 } }
  d.definition.screens = [{ name: 'root' }]
  return d
}

const eveningInNewYork = '2026-12-07T00:35:00Z'

const asked = (messages: unknown[]) =>
  Object.fromEntries(
    (messages as { updateDataModel: { path: string; value: unknown } }[]).map((m) => [
      m.updateDataModel.path,
      m.updateDataModel.value,
    ]),
  )

const lastBucket = (series: unknown): string => {
  const x = (series as { x: { key: string }[] }).x
  return x[x.length - 1].key
}

test('a report dated the device’s evening today counts offline while UTC is on the next day', () => {
  vi.useFakeTimers()
  vi.setSystemTime(new Date(eveningInNewYork))
  vi.stubEnv('TZ', 'America/New_York')
  const row = { id: 1, day: '2026-12-06' }
  const held = reports([row])
  const [, data] = viewOf(held, []) as { updateDataModel: { value: Record<string, unknown> } }[]
  expect(data.updateDataModel.value.reports_today).toBe('1')
  expect(data.updateDataModel.value._items_today).toEqual([row])
  expect(lastBucket(data.updateDataModel.value.reports_by_day)).toBe('2026-12-06')
  const answered = asked(answerChange(held, [], 'save', 'update', 1))
  expect(answered['/reports_today']).toBe('1')
  expect(answered['/_items_today']).toEqual([row])
  expect(lastBucket(answered['/reports_by_day'])).toBe('2026-12-06')
})

test('a device east of UTC counts its own day on load and after an action while UTC is still on the day before', () => {
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-12-06T12:00:00Z'))
  vi.stubEnv('TZ', 'Pacific/Auckland')
  const row = { id: 1, day: '2026-12-07' }
  const held = reports([row])
  const [, data] = viewOf(held, []) as { updateDataModel: { value: Record<string, unknown> } }[]
  expect(data.updateDataModel.value.reports_today).toBe('1')
  expect(data.updateDataModel.value._items_today).toEqual([row])
  expect(lastBucket(data.updateDataModel.value.reports_by_day)).toBe('2026-12-07')
  const answered = asked(answerChange(held, [], 'save', 'update', 1))
  expect(answered['/reports_today']).toBe('1')
  expect(answered['/_items_today']).toEqual([row])
  expect(lastBucket(answered['/reports_by_day'])).toBe('2026-12-07')
})

test('a monthly summary offline follows the device’s month on load and after an action', () => {
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-12-31T20:00:00Z'))
  vi.stubEnv('TZ', 'Pacific/Auckland')
  const held = download([
    { id: 1, amount: 10, spent_on: '2027-01-02' },
    { id: 2, amount: 5, spent_on: '2026-12-20' },
  ])
  held.definition.screens = [{ name: 'root' }]
  const [, data] = viewOf(held, []) as { updateDataModel: { value: Record<string, unknown> } }[]
  expect(data.updateDataModel.value.month).toBe('10.00')
  const answered = asked(answerChange(held, [], 'save', 'update', 1))
  expect(answered['/month']).toBe('10.00')
})

test('the same instant is the next day on a device east of UTC', () => {
  vi.useFakeTimers()
  vi.setSystemTime(new Date(eveningInNewYork))
  vi.stubEnv('TZ', 'Pacific/Auckland')
  const held = reports([{ id: 1, day: '2026-12-06' }])
  const [, data] = viewOf(held, []) as { updateDataModel: { value: Record<string, unknown> } }[]
  expect(data.updateDataModel.value.reports_today).toBe('0')
  expect(data.updateDataModel.value._items_today).toEqual([])
  expect(lastBucket(data.updateDataModel.value.reports_by_day)).toBe('2026-12-07')
})
