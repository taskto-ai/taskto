import { useEffect, useRef, useState } from 'react'
import { useT } from '../i18n'
import { IconButton } from '../ui/IconButton'
import { Notice } from '../ui/Notice'
import { useSpeech } from './Speech'

export function SpeakTurn({ keys }: { keys: string[] }) {
  const speech = useSpeech()
  const t = useT()
  const [playing, setPlaying] = useState(false)
  const run = useRef(0)
  const cancel = speech?.cancel
  const joined = keys.join(' ')
  useEffect(
    () => () => {
      run.current++
      setPlaying(false)
      for (const key of joined.split(' ')) cancel?.(key)
    },
    [joined, cancel],
  )
  if (!speech?.enabled) return null
  const stop = () => {
    run.current++
    for (const key of keys) speech.cancel(key)
    setPlaying(false)
  }
  const start = async () => {
    const mine = ++run.current
    setPlaying(true)
    for (const key of keys) {
      const result = await speech.play(key)
      if (run.current !== mine || result !== 'completed') break
    }
    if (run.current === mine) setPlaying(false)
  }
  const failed = speech.active === null && keys.includes(speech.error?.key ?? '')
  return (
    <>
      <IconButton
        size="sm"
        icon={playing ? 'stop' : 'play'}
        label={playing ? t('conversations.voice.stop') : t('conversations.voice.play')}
        onClick={playing ? stop : start}
      />
      {failed && speech.error && (
        <Notice tone="danger">
          {speech.error.text === 'audio' ? t('conversations.voice.failed') : speech.error.text}
        </Notice>
      )}
    </>
  )
}
