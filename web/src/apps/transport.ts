import type { MessageProcessor } from '@a2ui/web_core/v0_9'
import { type AppEffect, api, NetworkError, type PreviewReply, type PreviewRow } from '../api'
import { withOperation } from './operations'
import type { AppFiles } from './PhotoInput'

export type ActionPayload = Parameters<NonNullable<ConstructorParameters<typeof MessageProcessor>[1]>>[0]

export type AppTransport = {
  load(): Promise<unknown[]>
  act(action: ActionPayload, confirm?: string[]): Promise<unknown[]>
  asksBefore?(name: string): boolean
  files?: AppFiles
  simulate?(action: ActionPayload): Promise<AppEffect[]>
  sources?(): Promise<unknown[]>
}

export function previewTransport(base: string): AppTransport {
  let rows: PreviewRow[] | undefined
  let effects: AppEffect[] = []
  let queue: Promise<unknown> = Promise.resolve()
  const step = (action?: ActionPayload, fresh = false, confirm: string[] = []): Promise<unknown[]> => {
    const run = queue.then(async () => {
      if (fresh) rows = undefined
      const reply = await api<PreviewReply>(`${base}/preview`, {
        method: 'POST',
        body: action && rows ? { rows, action, confirm } : {},
      })
      rows = reply.rows
      effects = reply.effects ?? []
      return reply.messages
    })
    queue = run.catch(() => undefined)
    return run
  }
  return {
    load: () => step(undefined, true),
    act: (action, confirm) => step(action, false, confirm),
    simulate: async () => effects,
  }
}

export function httpTransport(
  base: string,
  release?: number | 'draft',
  opts: {
    screen?: string
    widget?: string
    requireAgentConsent?: boolean
    onNetworkError?: (action: ActionPayload, operation: string) => Promise<unknown[] | undefined>
  } = {},
): AppTransport {
  const query = (params: Record<string, string | number | undefined>) => {
    const q = new URLSearchParams()
    for (const [key, value] of Object.entries(params)) if (value !== undefined) q.set(key, String(value))
    const text = q.toString()
    return text ? `?${text}` : ''
  }
  if (release === 'draft') return previewTransport(base)
  const scope = `${base}|${release ?? 'live'}|${opts.widget ?? ''}`
  const post = (path: string, action: ActionPayload) =>
    withOperation(scope, action, (operation) =>
      api<unknown[]>(path, {
        method: 'POST',
        body: {
          ...action,
          operation,
          ...(release === undefined ? {} : { release }),
          ...(opts.requireAgentConsent ? { require_agent_consent: true } : {}),
        },
      }).catch(async (e: unknown) => {
        if (e instanceof NetworkError && opts.onNetworkError) {
          const queued = await opts.onNetworkError(action, operation)
          if (queued) return queued
        }
        throw e
      }),
    )
  if (opts.widget !== undefined) {
    return {
      load: () => api<unknown[]>(`${base}/surface${query({ widget: opts.widget })}`),
      act: (action) => post(`${base}/actions${query({ widget: opts.widget })}`, action),
    }
  }
  return {
    files: { base, uploads: true },
    load: () => api<unknown[]>(`${base}/surface${query({ release, screen: opts.screen })}`),
    act: (action) => post(`${base}/actions`, action),
    sources: () => api<unknown[]>(`${base}/data-sources/values${query({ release })}`),
  }
}
