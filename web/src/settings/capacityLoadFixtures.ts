import type { LoadBackup, LoadQueue, LoadReport, LoadRoute } from '../api'

export const loadNow = '2026-12-10T08:21:00Z'
export const loadSince = '2026-12-10T08:00:00Z'

const noClasses = { informational: 0, success: 0, redirect: 0, client_error: 0, server_error: 0 }

export const queue = (over: Partial<LoadQueue> = {}): LoadQueue => ({
  pending: 0,
  running: 0,
  overdue: 0,
  oldest_due_seconds: 0,
  truncated: false,
  ...over,
})

export const route = (pattern: string, requests: number, over: Partial<LoadRoute> = {}): LoadRoute => ({
  route: pattern,
  requests,
  classes: { ...noClasses, success: requests },
  total_millis: requests * 8,
  latency_millis: [
    { up_to_millis: 5, count: requests },
    { up_to_millis: 10, count: 0 },
    { up_to_millis: null, count: 0 },
  ],
  ...over,
})

export const backup = (over: Partial<LoadBackup> = {}): LoadBackup => ({
  health: 'ok',
  interval_seconds: 86400,
  retry_window_seconds: 7200,
  last_success_age_seconds: 21600,
  due_in_seconds: 68400,
  last_duration_seconds: 90,
  last_bytes: 5e6,
  last_added_bytes: 1e6,
  worst_case_loss_seconds: 90090,
  ...over,
})

export function loadReport(over: Partial<LoadReport> = {}): LoadReport {
  const routes = [
    route('GET /api/workspaces/{workspace}/tokens', 30),
    route('POST /api/workspaces/{workspace}/tokens', 10),
    route('GET /api/me', 60),
  ]
  return {
    since: loadSince,
    now: loadNow,
    in_flight: 3,
    requests: 100,
    classes: { ...noClasses, success: 100 },
    routes,
    sqlite: { busy_returns: 2 },
    gauges: {
      queues: {
        jobs: [
          { kind: 'card.due-reminder', pending: 12, running: 1, overdue: 4, oldest_due_seconds: 90 },
          { kind: 'idle.kind', pending: 0, running: 0, overdue: 0, oldest_due_seconds: 0 },
        ],
        jobs_truncated: false,
        app_effects: queue({ pending: 5 }),
        integration_events: queue({ pending: 7, overdue: 2, oldest_due_seconds: 600 }),
        integration_messages: queue(),
      },
      turns: { running: 2, queued: 1 },
      cli_turns: { running: 1, waiting: 0, max_turns: 8, max_turns_per_person: 3, busiest_person: 1 },
      streams: { open: 9, topics: 4, refused: 6, max_per_person: 16 },
      conversation_streams: { open: 3, busiest_person: 2, max_per_person: 16 },
      browsers: { running: 1, max: 4 },
      backup: backup(),
      host: { samples: [] },
    },
    ...over,
  }
}
