import { expect, test } from 'vitest'
import {
  groupRoutes,
  isLoadStale,
  loadStaleAt,
  percentile,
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
  expect(routeGroupName('unmatched')).toBe('unmatched')
})

test('groups add up their routes and come busiest first', () => {
  const groups = groupRoutes([
    route('GET /api/workspaces/{workspace}/tokens', 30),
    route('POST /api/workspaces/{workspace}/tokens', 10, { total_millis: 400 }),
    route('GET /api/me', 60),
  ])
  expect(groups.map((g) => [g.name, g.requests])).toEqual([
    ['me', 60],
    ['tokens', 40],
  ])
  expect(groups[1].totalMillis).toBe(30 * 8 + 400)
  expect(groups[1].buckets[0].count).toBe(40)
  expect(groups[1].buckets[2].up_to_millis).toBeNull()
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

test('a load answer is old five minutes after the server read it', () => {
  const at = Date.parse(loadNow)
  const report = loadReport()
  expect(loadStaleAt(report)).toBe(at + 5 * 60 * 1000)
  expect(isLoadStale(report, at + 5 * 60 * 1000)).toBe(false)
  expect(isLoadStale(report, at + 5 * 60 * 1000 + 1)).toBe(true)
})
