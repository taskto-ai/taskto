import { useEffect, useRef } from 'react'
import type { ModelRef } from './ModelPicker'

export const READ_AGAIN_MS = 5_000
export const READ_AGAIN_TIMES = 24

export function useModelBeingRead(model: ModelRef | undefined, waiting: boolean, read: () => void) {
  const again = useRef(read)
  again.current = read
  const chosen = waiting && model ? JSON.stringify([model.provider, model.model_id]) : null
  useEffect(() => {
    if (!chosen) return
    let left = READ_AGAIN_TIMES
    const timer = window.setInterval(() => {
      if (document.visibilityState !== 'visible') return
      again.current()
      left -= 1
      if (left === 0) window.clearInterval(timer)
    }, READ_AGAIN_MS)
    return () => window.clearInterval(timer)
  }, [chosen])
}
