import { useLayoutEffect, useRef, useState, useSyncExternalStore } from 'react'
import { errorText, NetworkError } from './api'

function subscribe(onChange: () => void) {
  window.addEventListener('online', onChange)
  window.addEventListener('offline', onChange)
  return () => {
    window.removeEventListener('online', onChange)
    window.removeEventListener('offline', onChange)
  }
}

export function isOnline(): boolean {
  return typeof navigator === 'undefined' || navigator.onLine !== false
}

export function useOnline(): boolean {
  return useSyncExternalStore(subscribe, isOnline, () => true)
}

export function onReconnect(fn: () => void): () => void {
  window.addEventListener('online', fn)
  return () => window.removeEventListener('online', fn)
}

export function useReconnectClear(active: boolean, clear: () => void) {
  const latest = useRef(clear)
  latest.current = clear
  // Subscribe before the error is painted so an immediate reconnect cannot be missed.
  useLayoutEffect(() => {
    if (!active) return
    return onReconnect(() => latest.current())
  }, [active])
}

export function useRequestError(): readonly [string | null, (error: unknown) => void, () => void] {
  const [failure, setFailure] = useState<{ text: string; network: boolean } | null>(null)
  useReconnectClear(failure?.network === true, () => setFailure(null))
  return [
    failure?.text ?? null,
    (error) =>
      setFailure(
        typeof error === 'string'
          ? { text: error, network: false }
          : { text: errorText(error), network: error instanceof NetworkError },
      ),
    () => setFailure(null),
  ] as const
}
