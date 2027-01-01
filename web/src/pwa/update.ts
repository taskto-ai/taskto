import { useSyncExternalStore } from 'react'

const SW_URL = '/sw.js'
const ACTIVATION_TIMEOUT_MS = 15_000
const BUILD_ANSWER_MS = 3000
const CHECK_EVERY_MS = 30 * 60 * 1000

export const SERVER_VERSION_HEADER = 'X-Taskto-Version'

type Dismissal = { version: string | null }

let ready = false
let dismissal: Dismissal | null = null
let builtFor: string | null = null
let lastSeen: string | null = null
let outdated = false
let applying: ReturnType<typeof setTimeout> | undefined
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

function assetsOf(page: Document): string[] {
  const named = page.querySelectorAll('script[src^="/assets/"], link[rel="stylesheet"][href^="/assets/"]')
  return [...named].map((el) => el.getAttribute('src') ?? el.getAttribute('href') ?? '')
}

const pageAssets = typeof document === 'undefined' ? [] : assetsOf(document)

async function isBuildOf(worker: ServiceWorker, assets: string[]): Promise<boolean | null> {
  const { port1, port2 } = new MessageChannel()
  try {
    return await new Promise<boolean | null>((resolve) => {
      const timer = setTimeout(() => resolve(null), BUILD_ANSWER_MS)
      port1.onmessage = ({ data }) => {
        clearTimeout(timer)
        resolve(typeof data === 'boolean' ? data : null)
      }
      worker.postMessage({ type: 'IS_BUILD', assets }, [port2])
    })
  } catch {
    return null
  } finally {
    port1.close()
  }
}

export function track(
  registration: Registration,
  container: Container,
  reload: () => void = () => location.reload(),
  assets: string[] = pageAssets,
) {
  const consider = async (worker: ServiceWorker | null) => {
    if (!worker || !container.controller) return
    const same = assets.length > 0 && (await isBuildOf(worker, assets)) === true
    if (worker.state !== 'installed') return
    if (!same) {
      setWaiting(worker)
      return
    }
    setWaiting(null)
    worker.postMessage({ type: 'TAKE_OVER' })
  }
  const compareWith = async (controller: ServiceWorker) => {
    waiting = null
    const same = await isBuildOf(controller, assets)
    if (waiting || container.controller !== controller) return
    ready = same === false
    emit()
  }
  void consider(registration.waiting)
  registration.addEventListener('updatefound', () => {
    const worker = registration.installing
    if (!worker) return
    worker.addEventListener('statechange', () => {
      if (worker.state === 'installed') void consider(worker)
    })
  })
  container.addEventListener('controllerchange', () => {
    const requested = applying !== undefined
    clearTimeout(applying)
    applying = undefined
    if (!requested && container.controller && assets.length > 0) {
      void compareWith(container.controller)
      return
    }
    setWaiting(null)
    if (requested) reload()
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
    if (ready || outdated) reload()
    return
  }
  if (applying !== undefined) return
  applying = setTimeout(() => {
    applying = undefined
    emit()
  }, ACTIVATION_TIMEOUT_MS)
  try {
    waiting.postMessage({ type: 'SKIP_WAITING' })
  } catch {
    clearTimeout(applying)
    applying = undefined
  }
  emit()
}

export function dismissUpdate() {
  dismissal = { version: outdated ? lastSeen : null }
  emit()
}

function subscribe(listener: () => void) {
  listeners.add(listener)
  return () => listeners.delete(listener)
}

function promptState() {
  if (applying !== undefined) return 'applying'
  return (ready || outdated) && dismissal === null ? 'ready' : null
}

export function useUpdatePrompt() {
  return useSyncExternalStore(subscribe, promptState, () => null)
}

export function resetUpdateState() {
  clearTimeout(applying)
  applying = undefined
  ready = outdated = false
  dismissal = null
  builtFor = lastSeen = null
  waiting = null
  emit()
}
