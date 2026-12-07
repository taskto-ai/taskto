import { expect, test } from 'vitest'
import { mergeTurns, parseTurns, type TurnMetrics, transcript } from './transcript'

const turn = (first: number, last: number, extra: Partial<TurnMetrics> = {}): TurnMetrics => ({
  first_entry: first,
  last_entry: last,
  input_tokens: 1,
  output_tokens: 2,
  cache_read_tokens: 3,
  cache_write_tokens: 4,
  ...extra,
})

test('a turn keeps its time and all four counts', () => {
  const full = turn(1, 3, { started_at: '2026-12-06T10:00:00Z', ended_at: '2026-12-06T10:00:02Z', duration_ms: 2000 })
  expect(parseTurns([full])).toEqual([full])
  expect(transcript({ entries: [], turns: [full] }).turns).toEqual([full])
})

test('anything that is not a turn is dropped, and nothing is guessed', () => {
  const bad: unknown[] = [
    null,
    'x',
    { ...turn(1, 3), input_tokens: -1 },
    { ...turn(1, 3), output_tokens: '2' },
    { ...turn(1, 3), cache_read_tokens: 1.5 },
    { ...turn(1, 3), cache_write_tokens: undefined },
    turn(3, 1),
    turn(0, 1),
  ]
  expect(parseTurns(bad)).toEqual([])
  expect(parseTurns(undefined)).toEqual([])
  expect(parseTurns({ first_entry: 1 })).toEqual([])
  const odd = parseTurns([{ ...turn(1, 2), started_at: 'soon', ended_at: 5, duration_ms: -3 }])
  expect(odd).toEqual([turn(1, 2)])
})

test('a turn seen again with more entries replaces the shorter one', () => {
  const merged = mergeTurns([turn(5, 6), turn(1, 2)], [turn(5, 8, { output_tokens: 9 }), turn(3, 4)])
  expect(merged.map((t) => [t.first_entry, t.last_entry])).toEqual([
    [1, 2],
    [3, 4],
    [5, 8],
  ])
  expect(merged[2]?.output_tokens).toBe(9)
  expect(mergeTurns([turn(5, 8)], [turn(5, 6)])).toEqual([turn(5, 8)])
})
