import { useEffect, useState } from 'react'
import { REDUCED_MOTION, useMediaQuery } from '../media'
import type { DrawableSvg } from './drawableSvg'
import { drawSvg } from './drawSvg'
import { marksIn } from './marks'

export interface DrawingLimits {
  maxBytes: number
  maxMarks: number
}

export function useDrawnSvg(
  source: string,
  wanted: boolean,
  { maxBytes, maxMarks }: DrawingLimits,
): DrawableSvg | 'failed' | null {
  const still = useMediaQuery(REDUCED_MOTION)
  const [drawn, setDrawn] = useState<DrawableSvg | 'failed' | null>(null)
  useEffect(() => {
    if (!wanted) return
    const gone = new AbortController()
    const { signal } = gone
    const checked = marksIn(source) > maxMarks ? Promise.resolve(null) : drawSvg(source, { signal, still, maxBytes })
    checked.then(
      (picture) => {
        if (!signal.aborted) setDrawn(picture ?? 'failed')
      },
      () => undefined,
    )
    return () => {
      gone.abort()
      setDrawn(null)
    }
  }, [source, wanted, still, maxBytes, maxMarks])
  return drawn
}
