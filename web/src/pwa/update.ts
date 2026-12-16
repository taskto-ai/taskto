import { useSyncExternalStore } from 'react'

const SW_URL = '/sw.js'
const CHECK_EVERY_MS = 30 * 60 * 1000

export const SERVER_VERSION_HEADER = 'X-Taskto-Version'

type Dismissal = { version: string | null }

let ready = false
let dismissal: Dismissal | null = null
let builtFor: string | null = null
let lastSeen: string | null = null
let outdated = false
let asked = false
const listeners = new Set<() => void>()
let waiting: ServiceWorker | null = null

function emit() {
  for (const l of listeners) l()
}

function dismissedForSeenRelease() {
  return dismissal !== null && dismissal.version !== null && outdated && dismissal.version === lastSeen
}

function setWaiting(worker: ServiceWorker | null) {
  waiting = worker
  ready = worker !== null
  if (worker && !dismissedForSeenRelease()) dismissal = null
  emit()
}

export interface Container {
  controller: ServiceWorker | null
  addEventListener(type: 'controllerchange', listener: () => void): void
}
export interface Registration {
  waiting: ServiceWorker | null
  installing: ServiceWorker | null
  addEventListener(type: 'updatefound', listener: () => void): void
  update(): Promise<unknown>
}

export function track(registration: Registration, container: Container, reload: () => void = () => location.reload()) {
  const consider = (worker: ServiceWorker | null) => {
    if (worker && container.controller) setWaiting(worker)
  }
  consider(registration.waiting)
  registration.addEventListener('updatefound', () => {
    const worker = registration.installing
    if (!worker) return
    worker.addEventListener('statechange', () => {
      if (worker.state === 'installed') consider(worker)
    })
  })
  container.addEventListener('controllerchange', () => {
    setWaiting(null)
    if (asked) reload()
  })
}

export function registerServiceWorker() {
  if (!import.meta.env.PROD || !('serviceWorker' in navigator) || !window.isSecureContext) return
  const container = navigator.serviceWorker
  const start = async () => {
    let registration: ServiceWorkerRegistration
    try {
      registration = await container.register(SW_URL, { scope: '/', updateViaCache: 'none' })
    } catch {
      return
    }
    track(registration, container)
    let last = Date.now()
    document.addEventListener('visibilitychange', () => {
      if (document.visibilityState !== 'visible' || Date.now() - last < CHECK_EVERY_MS) return
      last = Date.now()
      registration.update().catch(() => {})
    })
  }
  if (document.readyState === 'complete') void start()
  else window.addEventListener('load', () => void start(), { once: true })
}

function builtVersion(): string | null {
  const version: unknown = import.meta.env.VITE_TASKTO_VERSION
  return typeof version === 'string' && version !== '' ? version : null
}

export function appVersion() {
  return builtVersion() ?? builtFor
}

export function noteServerVersion(version: string | null) {
  if (!version) return
  builtFor ??= builtVersion() ?? version
  if (version === lastSeen) return
  lastSeen = version
  outdated = version !== builtFor
  if (dismissal && dismissal.version !== version) {
    if (dismissal.version === null && ready && outdated) dismissal = { version }
    else if (dismissal.version !== null) dismissal = null
  }
  emit()
}

export function applyUpdate(reload: () => void = () => location.reload()) {
  if (!waiting) {
    if (outdated) reload()
    return
  }
  asked = true
  waiting.postMessage({ type: 'SKIP_WAITING' })
}

export function dismissUpdate() {
  dismissal = { version: outdated ? lastSeen : null }
  emit()
}

function subscribe(listener: () => void) {
  listeners.add(listener)
  return () => listeners.delete(listener)
}

export function useUpdatePrompt(): boolean {
  return useSyncExternalStore(
    subscribe,
    () => (ready || outdated) && dismissal === null,
    () => false,
  )
}

export function resetUpdateState() {
  ready = asked = outdated = false
  dismissal = null
  builtFor = lastSeen = null
  waiting = null
  emit()
}
