import { useEffect, useState } from 'react'
import { useT } from '../i18n'
import { REDUCED_MOTION, useMediaQuery } from '../media'
import { PaperPlane } from '../ui/PaperPlane'
import { ShimmerText } from '../ui/ShimmerText'
import { VisuallyHidden } from '../ui/VisuallyHidden'

export const PHRASE_MS = 5000

const PHRASES = [
  'conversations.agentWorkingLive',
  'conversations.flight.course',
  'conversations.flight.tailwind',
  'conversations.flight.altitude',
  'conversations.flight.clouds',
  'conversations.flight.circling',
  'conversations.flight.landing',
] as const

export function WorkingLine() {
  const t = useT()
  const still = useMediaQuery(REDUCED_MOTION)
  const [turn, setTurn] = useState(0)
  useEffect(() => {
    if (still) return
    const timer = setInterval(() => setTurn((n) => n + 1), PHRASE_MS)
    return () => clearInterval(timer)
  }, [still])
  const phrase = PHRASES[still ? 0 : turn % PHRASES.length]
  return (
    <>
      <PaperPlane />
      <span key={phrase} className="ui-chat-phrase" aria-hidden="true">
        <ShimmerText>{t(phrase)}</ShimmerText>
      </span>
      <VisuallyHidden>{t('conversations.agentWorking')}</VisuallyHidden>
    </>
  )
}
