import { useLayoutEffect, useSyncExternalStore } from 'react'

let drawn: ReadonlyMap<string, number> = new Map()
const listeners = new Set<() => void>()

function add(key: string, by: number) {
  const next = new Map(drawn)
  const count = (next.get(key) ?? 0) + by
  if (count > 0) next.set(key, count)
  else next.delete(key)
  drawn = next
  for (const listener of [...listeners]) listener()
}

function subscribe(listener: () => void) {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

export function useMarkDrawnInline(key: string) {
  useLayoutEffect(() => {
    add(key, 1)
    return () => add(key, -1)
  }, [key])
}

export const useDrawnInline = () => useSyncExternalStore(subscribe, () => drawn)
