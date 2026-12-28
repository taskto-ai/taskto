import { useCallback, useSyncExternalStore } from 'react'
import { onSessionChange } from '../session'
import { checkedPicture, type DrawPicture, readSavedPicture } from './pictureFile'
import type { TurnPicture } from './turnPictures'

export type SharedPicture = 'loading' | 'failed' | { src: string }

type Version = Pick<TurnPicture, 'name' | 'saved' | 'current'>

type Entry = {
  holders: Set<() => void>
  shown: SharedPicture
  draw: (still: boolean) => void
  close: () => void
}

const entries = new Map<string, Entry>()

export const isHeld = ({ current }: Version) => entries.has(current)

function open(picture: Version): Entry {
  const reading = new AbortController()
  let drawing = new AbortController()
  let checked: Promise<DrawPicture | null> | undefined
  let drawnStill: boolean | undefined
  let url: string | undefined

  const show = (shown: SharedPicture) => {
    entry.shown = shown
    for (const told of [...entry.holders]) told()
  }
  const letGo = () => {
    drawing.abort()
    if (url) URL.revokeObjectURL(url)
    url = undefined
  }
  const read = async () => {
    const bytes = await readSavedPicture(picture, reading.signal)
    return bytes && checkedPicture(picture.name, bytes)
  }
  const drawFrom = async (still: boolean, signal: AbortSignal) => {
    try {
      checked ??= read()
      const draw = await checked
      signal.throwIfAborted()
      const drawn = draw && (await draw(still, signal))
      if (signal.aborted) return
      if (drawn instanceof Blob) url = URL.createObjectURL(drawn)
      const src = drawn instanceof Blob ? url : drawn
      show(src ? { src } : 'failed')
    } catch {
      if (!signal.aborted) show('failed')
    }
  }
  const close = () => {
    unsubscribe()
    reading.abort()
    letGo()
  }
  const unsubscribe = onSessionChange(() => {
    close()
    show('failed')
  })
  const entry: Entry = {
    holders: new Set(),
    shown: 'loading',
    draw: (still) => {
      if (still === drawnStill || reading.signal.aborted) return
      drawnStill = still
      letGo()
      drawing = new AbortController()
      entry.shown = 'loading'
      void drawFrom(still, drawing.signal)
    },
    close,
  }
  return entry
}

function hold(picture: Version, still: boolean, told: () => void): () => void {
  const key = picture.current
  const entry = entries.get(key) ?? open(picture)
  entries.set(key, entry)
  entry.holders.add(told)
  entry.draw(still)
  return () => {
    entry.holders.delete(told)
    queueMicrotask(() => {
      if (entry.holders.size > 0 || entries.get(key) !== entry) return
      entries.delete(key)
      entry.close()
    })
  }
}

export function useSharedPicture(picture: Version, wanted: boolean, still: boolean): SharedPicture {
  const { name, saved, current } = picture
  const subscribe = useCallback(
    (told: () => void) => (wanted ? hold({ name, saved, current }, still, told) : () => {}),
    [name, saved, current, wanted, still],
  )
  return useSyncExternalStore(subscribe, () => (wanted && entries.get(current)?.shown) || 'loading')
}
