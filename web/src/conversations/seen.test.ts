// @vitest-environment jsdom

import { afterEach, beforeEach, expect, test } from 'vitest'
import { claimDrafts, forgetDrafts, readState } from '../uiState'
import { firstSeen, isUnread, MAX_SEEN, markRows, markSeen, readSeen, seenKey } from './seen'

const at = (n: number) =>
  `2026-12-01T10:${String(Math.floor(n / 60)).padStart(2, '0')}:${String(n % 60).padStart(2, '0')}.000Z`
const row = (id: number, n: number) => ({ id, updated_at: at(n) })

beforeEach(() => claimDrafts(1))
afterEach(() => forgetDrafts())

test('the first load marks nothing unread, and later activity does', () => {
  const state = firstSeen([row(1, 10), row(2, 20)])
  expect(isUnread(state, row(1, 10))).toBe(false)
  expect(isUnread(state, row(2, 20))).toBe(false)
  expect(isUnread(state, row(2, 21))).toBe(true)
  expect(isUnread(state, row(3, 30))).toBe(true)
})

test('without a map nothing is unread', () => {
  expect(isUnread(null, row(1, 10))).toBe(false)
})

test('marking a row seen keeps it read until it changes again', () => {
  let state = firstSeen([row(1, 10)])
  state = markSeen(state, row(1, 15))
  expect(isUnread(state, row(1, 15))).toBe(false)
  expect(isUnread(state, row(1, 16))).toBe(true)
})

test('a row that is already read leaves the map as it was', () => {
  const state = firstSeen([row(1, 10)])
  expect(markSeen(state, row(1, 10))).toBe(state)
})

test('a map of more than the cap keeps the newest and never makes an older read row unread', () => {
  let state = firstSeen([row(0, 0)])
  const total = MAX_SEEN + 20
  for (let i = 1; i <= total; i++) state = markSeen(state, row(i, i + 1))
  expect(Object.keys(state.seen).length).toBeLessThanOrEqual(MAX_SEEN)
  for (let i = 1; i <= total; i++) expect(isUnread(state, row(i, i + 1))).toBe(false)
  expect(isUnread(state, row(total + 1, total + 5))).toBe(true)
})

test('the map is kept for the signed-in person only', () => {
  const key = seenKey(7)
  expect(key).toBe('taskto:seen:1:7')
  localStorage.setItem(key as string, JSON.stringify(firstSeen([row(1, 10)])))
  expect(readSeen(key)).not.toBeNull()
  claimDrafts(2)
  expect(readState(key as string)).toBeNull()
  expect(readSeen(seenKey(7))).toBeNull()
})

test('a damaged map is read as no map', () => {
  const key = seenKey(7) as string
  for (const bad of ['not json', '{}', '{"baseline":1,"seen":{}}', '{"baseline":"","seen":{"1":2}}', 'null']) {
    localStorage.setItem(key, bad)
    expect(readSeen(key)).toBeNull()
  }
})

test('manual marks over the automatic cap leave unselected activity and future updates unread', () => {
  const state = firstSeen([row(1, 1)])
  const rows = Array.from({ length: MAX_SEEN + 1 }, (_, i) => row(i + 2, i + 10))
  const read = markRows(state, rows, false)
  expect(isUnread(read, row(1, 2))).toBe(true)
  expect(rows.every((r) => !isUnread(read, r))).toBe(true)
  expect(isUnread(read, row(2, 11))).toBe(true)
  const unread = markRows(read, rows, true)
  expect(rows.every((r) => isUnread(unread, r))).toBe(true)
})
