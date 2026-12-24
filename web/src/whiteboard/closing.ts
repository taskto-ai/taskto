import { errorText } from '../api'
import { t } from '../i18n'
import { dismissToast, toast } from '../ui/Toast'
import type { BoardSync } from './sync'

export const TELL_AFTER_MS = 3000

type Closing = { sync: BoardSync; done: Promise<void> }

const closing = new Map<string, Closing>()

const stay = (event: BeforeUnloadEvent) => {
  if ([...closing.values()].some(({ sync }) => sync.unsaved())) event.preventDefault()
}
const leave = () => {
  for (const { sync } of closing.values()) sync.leave()
}

export const beingSaved = (url: string): Promise<void> | null => closing.get(url)?.done ?? null

export function closeBoard(url: string, name: string, sync: BoardSync) {
  let finished = () => undefined as undefined
  let waiting: number | null = null
  const slow = setTimeout(() => {
    waiting = toast({ message: t('whiteboard.closing.saving', { name }), lasting: true })
  }, TELL_AFTER_MS)
  const goesOn = sync.finish((left, reason) => {
    clearTimeout(slow)
    if (waiting !== null) dismissToast(waiting)
    closing.delete(url)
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
  const done = new Promise<void>((resolve) => {
    finished = () => void resolve()
  })
  closing.set(url, { sync, done })
}
