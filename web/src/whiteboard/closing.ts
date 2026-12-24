import { errorText } from '../api'
import { t } from '../i18n'
import { dismissToast, toast } from '../ui/Toast'
import type { BoardSync } from './sync'

export const TELL_AFTER_MS = 3000

type Closing = { sync: BoardSync; done: Promise<void> }

const closing = new Map<string, Set<Closing>>()

const every = () => [...closing.values()].flatMap((saves) => [...saves])

const stay = (event: BeforeUnloadEvent) => {
  if (every().some(({ sync }) => sync.unsaved())) event.preventDefault()
}
const leave = () => {
  for (const { sync } of every()) sync.leave()
}

export function beingSaved(url: string): Promise<void> | null {
  const saves = closing.get(url)
  if (!saves) return null
  return Promise.all([...saves].map(({ done }) => done)).then(() => beingSaved(url) ?? undefined)
}

export function closeBoard(url: string, name: string, sync: BoardSync) {
  let finished = () => undefined as undefined
  const done = new Promise<void>((resolve) => {
    finished = () => void resolve()
  })
  const save: Closing = { sync, done }
  let waiting: number | null = null
  const slow = setTimeout(() => {
    waiting = toast({ message: t('whiteboard.closing.saving', { name }), lasting: true })
  }, TELL_AFTER_MS)
  const goesOn = sync.finish((left, reason) => {
    clearTimeout(slow)
    if (waiting !== null) dismissToast(waiting)
    const saves = closing.get(url)
    saves?.delete(save)
    if (!saves?.size) closing.delete(url)
    if (!closing.size) {
      window.removeEventListener('beforeunload', stay)
      window.removeEventListener('pagehide', leave)
    }
    if (left === 'saved' && waiting !== null)
      toast({ message: t('whiteboard.closing.saved', { name }), tone: 'success' })
    if (left === 'lost') {
      const why = reason ? errorText(reason) : ''
      toast({ message: t('whiteboard.closing.lost', { name, reason: why }).trim(), tone: 'danger', lasting: true })
    }
    finished()
  })
  if (!goesOn) {
    clearTimeout(slow)
    return
  }
  if (!closing.size) {
    window.addEventListener('beforeunload', stay)
    window.addEventListener('pagehide', leave)
  }
  closing.set(url, (closing.get(url) ?? new Set()).add(save))
}
