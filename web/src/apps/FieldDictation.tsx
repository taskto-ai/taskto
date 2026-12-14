import { useId } from 'react'
import { useDictation } from '../conversations/Dictation'
import { clock } from '../conversations/recorder'
import { useFormat, useT } from '../i18n'
import { Button } from '../ui/Button'
import { IconButton } from '../ui/IconButton'
import { Spinner } from '../ui/Spinner'
import './capture.css'
import { useOnline } from '../connection'

export function FieldDictation({
  workspace,
  field,
  onText,
}: {
  workspace: number
  field: string
  onText: (text: string) => void
}) {
  const t = useT()
  const f = useFormat()
  const online = useOnline()
  const { state, unavailable } = useDictation({
    workspace,
    disabled: !online,
    onText,
    shareStatus: true,
  })
  const label = t('apps.dictation.dictate', { field })
  const why = useId()
  const reason = !online || unavailable !== undefined
  if (online && !state) return null
  const phase = state?.phase ?? 'idle'
  return (
    <div className="ui-dictate">
      <span className="ui-dictate-controls">
        {phase === 'recording' && state ? (
          <>
            <span className="ui-dictate-clock" role="timer" aria-label={t('conversations.dictation.recorded')}>
              {t('conversations.dictation.elapsed', { elapsed: clock(state.elapsed), max: clock(state.max) })}
            </span>
            <Button size="sm" variant="ghost" onClick={state.cancel}>
              {t('common.cancel')}
            </Button>
            <IconButton icon="stop" label={t('conversations.dictation.stop')} onClick={state.stop} />
          </>
        ) : (
          <IconButton
            icon="mic"
            label={label}
            disabled={!online || !state?.canStart}
            title={!online ? t('apps.dictation.offline') : (unavailable ?? t('apps.dictation.title'))}
            aria-describedby={reason ? why : undefined}
            aria-busy={phase === 'starting' || phase === 'transcribing' || undefined}
            onClick={() => state?.start()}
          />
        )}
        {phase === 'transcribing' && (
          <span className="ui-dictate-note">
            <Spinner size="sm" /> {t('conversations.dictation.transcribing')}
          </span>
        )}
      </span>
      {!online && (
        <span role="status" className="ui-dictate-note ui-dictate-long" id={why}>
          {t('apps.dictation.offline')}
        </span>
      )}
      {online && unavailable !== undefined && (
        <span role="status" className="ui-dictate-note ui-dictate-long" id={why}>
          {t('apps.dictation.unavailable', { reason: unavailable })}
        </span>
      )}
      {state?.consent && (
        <span role="status" className="ui-dictate-note ui-dictate-long">
          {t('conversations.dictation.consent', { size: f.bytes(state.consent.size) })}
          <Button size="sm" variant="ghost" onClick={state.consent.decline}>
            {t('common.cancel')}
          </Button>
          <Button size="sm" onClick={state.consent.accept}>
            {t('conversations.dictation.consentGo')}
          </Button>
        </span>
      )}
      {state?.preparing !== undefined && (
        <span role="status" className="ui-dictate-note ui-dictate-long">
          {t('conversations.dictation.preparing', { percent: f.number(state.preparing, { style: 'percent' }) })}
        </span>
      )}
      {state?.error && (
        <span role={state.quiet ? 'status' : 'alert'} className="ui-dictate-error">
          {state.error}
          {state.retry && (
            <Button size="sm" onClick={state.retry}>
              {t('app.tryAgain')}
            </Button>
          )}
        </span>
      )}
    </div>
  )
}
