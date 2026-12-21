import { useEffect, useState } from 'react'
import type { LoadBucket, LoadReport, LoadRoute } from '../api'
import type { Clock } from '../clock'

const LOAD_STALE_AFTER_MS = 5 * 60 * 1000

export function loadStaleAt(receivedAt: number): number {
  return receivedAt + LOAD_STALE_AFTER_MS
}

export function isLoadStale(receivedAt: number, now: number): boolean {
  return now > loadStaleAt(receivedAt)
}

export function useWakeAt(clock: Clock, at: number | null) {
  const [, setWoken] = useState(0)
  useEffect(() => {
    if (at === null) return
    let cancel = () => {}
    const arm = () => {
      const wait = at - clock.now() + 1
      if (wait > 0) cancel = clock.after(wait, arm)
      else setWoken((n) => n + 1)
    }
    arm()
    return () => cancel()
  }, [clock, at])
}

export type RouteGroup = {
  name: string
  requests: number
  serverErrors: number
  totalMillis: number
  buckets: LoadBucket[]
}

export const REFUSED_LABELS = ['csrf', 'account', 'gateway', 'unmatched'] as const
export type RefusedLabel = (typeof REFUSED_LABELS)[number]

export function refusedLabel(pattern: string): RefusedLabel | null {
  return REFUSED_LABELS.find((label) => label === pattern) ?? null
}

export function isBareLabel(pattern: string): boolean {
  return !pattern.includes('/') && !pattern.includes(' ')
}

export function routeGroupName(pattern: string): string {
  const path = pattern.includes(' ') ? pattern.slice(pattern.indexOf(' ') + 1) : pattern
  const segments = path.split('/').filter(Boolean)
  const placeholder = (s: string | undefined) => s?.startsWith('{') ?? false
  if (segments[0] === 'api') {
    const rest = segments.slice(1)
    if (rest[0] === 'workspaces' && placeholder(rest[1])) return rest[2] ?? 'workspaces'
    if (rest[0] === 'me' && rest[1] === 'workspaces' && placeholder(rest[2])) return `me/${rest[3] ?? 'workspaces'}`
    return rest[0] ?? 'api'
  }
  return segments[0] ?? '/'
}

function addTo(groups: Map<string, RouteGroup>, name: string, route: LoadRoute) {
  const group = groups.get(name) ?? { name, requests: 0, serverErrors: 0, totalMillis: 0, buckets: [] }
  group.requests += route.requests
  group.serverErrors += route.classes.server_error
  group.totalMillis += route.total_millis
  group.buckets = route.latency_millis.map((b, i) => ({
    up_to_millis: b.up_to_millis,
    count: b.count + (group.buckets[i]?.count ?? 0),
  }))
  groups.set(name, group)
}

const busiestFirst = (a: RouteGroup, b: RouteGroup) => b.requests - a.requests || a.name.localeCompare(b.name)

export type RouteGroups = {
  areas: RouteGroup[]
  refused: RouteGroup[]
  otherLabels: RouteGroup[]
}

export function groupRoutes(routes: LoadRoute[]): RouteGroups {
  const areas = new Map<string, RouteGroup>()
  const refused = new Map<string, RouteGroup>()
  const others = new Map<string, RouteGroup>()
  for (const route of routes) {
    if (refusedLabel(route.route)) addTo(refused, route.route, route)
    else if (isBareLabel(route.route)) addTo(others, route.route, route)
    else addTo(areas, routeGroupName(route.route), route)
  }
  return {
    areas: [...areas.values()].sort(busiestFirst),
    refused: REFUSED_LABELS.flatMap((label) => refused.get(label) ?? []),
    otherLabels: [...others.values()].sort(busiestFirst),
  }
}

export type Percentile = { upToMillis: number | null }

export function percentile(buckets: LoadBucket[], share: number): Percentile | null {
  const total = buckets.reduce((sum, b) => sum + b.count, 0)
  if (total <= 0) return null
  const target = Math.ceil(total * share)
  let seen = 0
  for (const bucket of buckets) {
    seen += bucket.count
    if (seen >= target) return { upToMillis: bucket.up_to_millis }
  }
  return { upToMillis: null }
}

export function slowestBound(buckets: LoadBucket[]): number | null {
  const bounds = buckets.map((b) => b.up_to_millis).filter((b): b is number => b !== null)
  return bounds.length > 0 ? Math.max(...bounds) : null
}

export function requestsPerSecond(report: LoadReport): number | null {
  const seconds = (Date.parse(report.now) - Date.parse(report.since)) / 1000
  return Number.isFinite(seconds) && seconds >= 1 ? report.requests / seconds : null
}
