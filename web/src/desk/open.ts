import { useSyncExternalStore } from 'react'

export type Opener = { beside: (path: string) => void; available: boolean }

export type BesideHandler = (path: string, focusStays: boolean) => void

let handler: BesideHandler | null = null
const listeners = new Set<() => void>()

export function setBesideHandler(next: BesideHandler | null) {
  if (handler === next) return
  const was = handler !== null
  handler = next
  if (was !== (next !== null)) for (const listener of listeners) listener()
}

export const besideHandler = (): BesideHandler | null => handler

export function useBesideAvailable(): boolean {
  return useSyncExternalStore(
    (listener) => {
      listeners.add(listener)
      return () => {
        listeners.delete(listener)
      }
    },
    () => handler !== null,
  )
}

export type TabHandler = (path: string, group: string | undefined, opened?: () => void) => boolean

let tabHandler: TabHandler | null = null

export function setTabHandler(next: TabHandler | null) {
  tabHandler = next
}

export const openTabHandler = (): TabHandler | null => tabHandler
