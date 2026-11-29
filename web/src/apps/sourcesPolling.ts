import { ApiError } from '../api'
import { steps } from '../session'

export const SOURCES_SECONDS = 60

export const SOURCES_KEY = '/_sources'

export function sourceSlots(model: unknown): string[] {
  if (typeof model !== 'object' || model === null || Array.isArray(model)) return []
  return Object.keys(model)
}

export function pollSources({
  load,
  apply,
  refused,
  seconds = SOURCES_SECONDS,
}: {
  load: () => Promise<unknown[]>
  apply: (messages: unknown[]) => void
  refused: () => void
  seconds?: number
}): () => void {
  const session = steps()
  let stopped = false
  let running = false
  const tick = async () => {
    if (stopped || running || document.visibilityState !== 'visible') return
    running = true
    try {
      const messages = await load()
      if (stopped || !session.ok()) return
      apply(messages)
    } catch (e) {
      if (stopped || !session.ok()) return
      if (e instanceof ApiError) refused()
    } finally {
      running = false
    }
  }
  const timer = setInterval(tick, seconds * 1000)
  const visible = () => void tick()
  document.addEventListener('visibilitychange', visible)
  return () => {
    stopped = true
    clearInterval(timer)
    document.removeEventListener('visibilitychange', visible)
  }
}
