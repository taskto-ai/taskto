import { ApiError } from '../api'
import { steps } from '../session'

export const SOURCES_SECONDS = 60

export const SOURCES_DEADLINE_SECONDS = 300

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
  deadline = SOURCES_DEADLINE_SECONDS,
}: {
  load: () => Promise<unknown[]>
  apply: (messages: unknown[]) => void
  refused: () => void
  seconds?: number
  deadline?: number
}): () => void {
  const session = steps()
  let stopped = false
  let running = false
  const tick = async () => {
    if (stopped || running || document.visibilityState !== 'visible') return
    running = true
    let timer: ReturnType<typeof setTimeout> | undefined
    try {
      const late = new Promise<never>((_, reject) => {
        timer = setTimeout(() => reject(new Error('timeout')), deadline * 1000)
      })
      const messages = await Promise.race([load(), late])
      if (stopped || !session.ok()) return
      apply(messages)
    } catch (e) {
      if (stopped || !session.ok()) return
      if (e instanceof ApiError) refused()
    } finally {
      clearTimeout(timer)
      running = false
    }
  }
  const clock = setInterval(tick, seconds * 1000)
  const visible = () => void tick()
  document.addEventListener('visibilitychange', visible)
  return () => {
    stopped = true
    clearInterval(clock)
    document.removeEventListener('visibilitychange', visible)
  }
}
