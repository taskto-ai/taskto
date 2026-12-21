import { expect, test } from 'vitest'
import {
  groupRoutes,
  isBareLabel,
  isLoadStale,
  loadStaleAt,
  percentile,
  refusedLabel,
  requestsPerSecond,
  routeGroupName,
  slowestBound,
} from './capacityLoadFigures'
import { loadNow, loadReport, route } from './capacityLoadFixtures'

test('a route pattern is grouped by the part of the API it belongs to', () => {
  expect(routeGroupName('GET /api/workspaces/{workspace}/tokens/{id}')).toBe('tokens')
  expect(routeGroupName('GET /api/workspaces/{workspace}')).toBe('workspaces')
  expect(routeGroupName('GET /api/me/workspaces/{workspace}/skills')).toBe('me/skills')
  expect(routeGroupName('POST /api/auth/login')).toBe('auth')
  expect(routeGroupName('POST /hooks/{public_id}')).toBe('hooks')
  expect(routeGroupName('GET /')).toBe('/')
})

test('the closed refused labels are recognised and any other bare label is told apart from a route', () => {
  for (const label of ['csrf', 'account', 'gateway', 'unmatched']) expect(refusedLabel(label)).toBe(label)
  expect(refusedLabel('GET /api/csrf')).toBeNull()
  expect(refusedLabel('other')).toBeNull()
  expect(isBareLabel('other')).toBe(true)
  expect(isBareLabel('GET /')).toBe(false)
  expect(isBareLabel('/api/me')).toBe(false)
})

test('groups add up their routes and come busiest first', () => {
  const { areas } = groupRoutes([
    route('GET /api/workspaces/{workspace}/tokens', 30),
    route('POST /api/workspaces/{workspace}/tokens', 10, { total_millis: 400 }),
    route('GET /api/me', 60),
  ])
  expect(areas.map((g) => [g.name, g.requests])).toEqual([
    ['me', 60],
    ['tokens', 40],
  ])
  expect(areas[1].totalMillis).toBe(30 * 8 + 400)
  expect(areas[1].buckets[0].count).toBe(40)
  expect(areas[1].buckets[2].up_to_millis).toBeNull()
})

test('refused labels and unknown bare labels are kept out of the API areas, even when an area has the same name', () => {
  const { areas, refused, otherLabels } = groupRoutes([
    route('unmatched', 3),
    route('csrf', 5),
    route('GET /api/workspaces/{workspace}/csrf', 7),
    route('GET /api/me', 60),
    route('mystery', 2),
    route('account', 1),
  ])
  expect(areas.map((g) => [g.name, g.requests])).toEqual([
    ['me', 60],
    ['csrf', 7],
  ])
  expect(refused.map((g) => [g.name, g.requests])).toEqual([
    ['csrf', 5],
    ['account', 1],
    ['unmatched', 3],
  ])
  expect(otherLabels.map((g) => [g.name, g.requests])).toEqual([['mystery', 2]])
})

test('the percentile is the upper bound of the bucket that holds it, or the open bucket', () => {
  const buckets = [
    { up_to_millis: 5, count: 90 },
    { up_to_millis: 10, count: 6 },
    { up_to_millis: null, count: 4 },
  ]
  expect(percentile(buckets, 0.5)).toEqual({ upToMillis: 5 })
  expect(percentile(buckets, 0.95)).toEqual({ upToMillis: 10 })
  expect(percentile(buckets, 0.99)).toEqual({ upToMillis: null })
  expect(percentile([{ up_to_millis: 5, count: 0 }], 0.95)).toBeNull()
  expect(slowestBound(buckets)).toBe(10)
})

test('the request rate is requests over the time counted, and unknown for under a second', () => {
  expect(requestsPerSecond(loadReport({ requests: 1260 }))).toBe(1)
  expect(requestsPerSecond(loadReport({ since: loadNow }))).toBeNull()
})

test('a load answer is old five minutes after the page received it, whatever the server’s clock says', () => {
  const received = Date.parse('2030-01-01T00:00:00Z')
  expect(loadStaleAt(received)).toBe(received + 5 * 60 * 1000)
  expect(isLoadStale(received, received + 5 * 60 * 1000)).toBe(false)
  expect(isLoadStale(received, received + 5 * 60 * 1000 + 1)).toBe(true)
})
