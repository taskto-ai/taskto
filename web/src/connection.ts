import { useEffect, useState, useSyncExternalStore } from 'react'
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

export function useRequestError(): readonly [string | null, (error: unknown) => void, () => void] {
  const [failure, setFailure] = useState<{ text: string; network: boolean } | null>(null)
  const network = failure?.network === true
  useEffect(() => {
    if (!network) return
    return onReconnect(() => setFailure(null))
  }, [network])
  return [
    failure?.text ?? null,
    (error) => setFailure({ text: errorText(error), network: error instanceof NetworkError }),
    () => setFailure(null),
  ] as const
}
