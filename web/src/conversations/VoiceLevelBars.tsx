import { useLayoutEffect, useRef } from 'react'
import { REDUCED_MOTION, useMediaQuery } from '../media'
import type { VoiceLevel } from './voiceLevel'
import './VoiceLevelBars.css'

export const BARS = 32
const KEYS = Array.from({ length: BARS }, (_, n) => n)

export function VoiceLevelBars({ level }: { level: VoiceLevel }) {
  const still = useMediaQuery(REDUCED_MOTION)
  const row = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    let history = new Array<number>(BARS).fill(0)
    const draw = (heights: number[]) => {
      const bars = row.current?.children ?? []
      for (let n = 0; n < bars.length; n++) {
        ;(bars[n] as HTMLElement).style.setProperty('--level', heights[n].toFixed(2))
      }
    }
    draw(history)
    return level.subscribe((levels) => {
      if (still) {
        const loudest = Math.max(...levels)
        draw(KEYS.map((n) => (n < Math.round(loudest * BARS) ? 1 : 0)))
        return
      }
      history = [...history, ...levels].slice(-BARS)
      draw(history)
    })
  }, [level, still])
  return (
    <div ref={row} className="ui-voice-level" data-still={still || undefined} aria-hidden="true">
      {KEYS.map((n) => (
        <span key={n} />
      ))}
    </div>
  )
}
