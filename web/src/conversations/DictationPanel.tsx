import { type KeyboardEvent, useId, useLayoutEffect, useRef, useState } from 'react'
import { useFormat, useT } from '../i18n'
import { Button } from '../ui/Button'
import { Icon } from '../ui/Icon'
import { PaperPlane } from '../ui/PaperPlane'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import type { DictationState } from './Dictation'
import { RecordingClock } from './RecordingClock'
import { VoiceLevelBars } from './VoiceLevelBars'
import type { VoiceLevel } from './voiceLevel'
import './DictationPanel.css'

const LABELS = {
  starting: 'conversations.dictation.starting',
  recording: 'conversations.dictation.listening',
  transcribing: 'conversations.dictation.transcribing',
} as const

const ANNOUNCEMENTS = { ...LABELS, recording: 'conversations.dictation.listeningStarted' } as const

export function DictationKeys({ phase }: { phase: DictationState['phase'] }) {
  const t = useT()
  return (
    <span aria-hidden="true">
      {t(phase === 'recording' ? 'conversations.dictation.keys' : 'conversations.dictation.keysCancel')}
    </span>
  )
}

export function DictationAnnouncer({ state }: { state: DictationState }) {
  const t = useT()
  const { phase, preparing } = state
  return (
    <>
      <VisuallyHidden status>{phase === 'idle' ? '' : t(ANNOUNCEMENTS[phase])}</VisuallyHidden>
      <VisuallyHidden status>
        {preparing === undefined ? '' : t('conversations.dictation.preparingStarted')}
      </VisuallyHidden>
    </>
  )
}

export function DictationPanel({ state, level }: { state: DictationState; level: VoiceLevel }) {
  const t = useT()
  const f = useFormat()
  const keys = useId()
  const panel = useRef<HTMLFieldSetElement>(null)
  const { phase, preparing } = state
  const [lastPreparing, setLastPreparing] = useState(preparing)
  if (preparing !== undefined && preparing !== lastPreparing) setLastPreparing(preparing)

  useLayoutEffect(() => {
    panel.current?.focus()
  }, [])
  useLayoutEffect(() => {
    void phase
    const now = document.activeElement
    if (!now || now === document.body) panel.current?.focus()
  }, [phase])

  const keyDown = (e: KeyboardEvent<HTMLFieldSetElement>) => {
    if (e.key === 'Escape') {
      e.preventDefault()
      e.stopPropagation()
      state.cancel()
    } else if (e.key === 'Enter' && e.target === e.currentTarget) {
      e.preventDefault()
      if (phase === 'recording' && !e.repeat) state.stop()
    }
  }
  if (phase === 'idle') return null
  return (
    <fieldset
      ref={panel}
      tabIndex={-1}
      className="ui-dictation-panel"
      data-phase={phase}
      aria-label={t('conversations.dictation.panel')}
      aria-describedby={keys}
      onKeyDown={keyDown}
    >
      <VisuallyHidden>
        <span id={keys}>{t('conversations.dictation.keysCancel')}</span>
      </VisuallyHidden>
      <div className="ui-dictation-status">
        <span className="ui-dictation-mark">
          <Icon name="mic" />
        </span>
        <div>
          <p className="ui-dictation-label">{t(LABELS[phase])}</p>
          {phase === 'recording' ? (
            <RecordingClock elapsed={state.elapsed} max={state.max} />
          ) : (
            <p className="ui-dictation-detail">
              {t(
                phase === 'starting'
                  ? 'conversations.dictation.startingHint'
                  : 'conversations.dictation.transcribingHint',
              )}
            </p>
          )}
        </div>
      </div>
      <div className="ui-dictation-signal">
        {phase === 'recording' && <VoiceLevelBars level={level} />}
        {phase === 'transcribing' && <PaperPlane compact />}
      </div>
      <div className="ui-dictation-actions">
        <Button variant="ghost" onClick={state.cancel}>
          {t('common.cancel')}
        </Button>
        {phase === 'recording' && (
          <Button variant="primary" onClick={state.stop}>
            {t('conversations.dictation.finish')}
          </Button>
        )}
      </div>
      {lastPreparing !== undefined && (
        <p className="ui-dictation-detail ui-dictation-preparing" data-over={preparing === undefined || undefined}>
          {t('conversations.dictation.preparing', { percent: f.number(lastPreparing, { style: 'percent' }) })}
        </p>
      )}
    </fieldset>
  )
}
