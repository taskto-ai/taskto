import { useT } from '../i18n'
import { clock } from './recorder'
import './RecordingClock.css'

export function RecordingClock({ elapsed, max }: { elapsed: number; max: number }) {
  const t = useT()
  return (
    <span className="ui-recording-clock" role="timer" aria-label={t('conversations.dictation.recorded')}>
      {t('conversations.dictation.elapsed', { elapsed: clock(elapsed), max: clock(max) })}
    </span>
  )
}
