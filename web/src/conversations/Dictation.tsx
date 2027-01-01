import { type ReactNode, useEffect, useRef, useState } from 'react'
import { ApiError, api, codeText, type DictationStatus, dictationPath, errorText } from '../api'
import { browserLocale, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Button } from '../ui/Button'
import { IconButton } from '../ui/IconButton'
import { Notice } from '../ui/Notice'
import './Dictation.css'
import { steps } from '../session'
import { encodeWav, type Recording, type StartRecording, startRecording, toBase64 } from './recorder'

type Phase = 'idle' | 'starting' | 'recording' | 'transcribing'

export interface DictationState {
  phase: Phase
  elapsed: number
  max: number
  canStart: boolean
  start: () => void
  stop: () => void
  cancel: () => void
  error: string | null
  quiet: boolean
  retry?: () => void
  consent?: { size: number; accept: () => void; decline: () => void }
  preparing?: number
}

const PREPARING_POLL = 3000

const SHARED_FOR = 5000
const shared = new Map<number, { at: number; status: Promise<DictationStatus> }>()

function sharedStatus(workspace: number): Promise<DictationStatus> {
  const known = shared.get(workspace)
  if (known && Date.now() - known.at < SHARED_FOR) return known.status
  const status = api<DictationStatus>(dictationPath(workspace))
  shared.set(workspace, { at: Date.now(), status })
  status.catch(() => shared.delete(workspace))
  return status
}

export function forgetSharedDictationStatus() {
  shared.clear()
}

export function useDictation({
  workspace,
  disabled,
  onText,
  record = startRecording,
  onFrame,
  shareStatus,
  name,
}: {
  workspace: number
  disabled?: boolean
  onText: (text: string) => void
  record?: StartRecording
  onFrame?: (frame: Float32Array) => void
  shareStatus?: boolean
  name?: { label: string; title: string }
}): { controls: ReactNode; message: ReactNode; unavailable?: string; state?: DictationState } {
  const t = useT()
  const f = useFormat()
  const status = useLoad(
    () => (shareStatus ? sharedStatus(workspace) : api<DictationStatus>(dictationPath(workspace))),
    [workspace, shareStatus],
  )
  const [phase, setPhase] = useState<Phase>('idle')
  const [elapsed, setElapsed] = useState(0)
  const [problem, setProblem] = useState<{ text: string; quiet: boolean } | null>(null)
  const error = problem?.text ?? null
  const setError = (text: string | null, quiet = false) => setProblem(text === null ? null : { text, quiet })
  const [unsent, setUnsent] = useState<Int16Array | null>(null)
  const [asking, setAsking] = useState(false)
  const recording = useRef<Recording | null>(null)
  const attempt = useRef(0)
  const request = useRef<AbortController | null>(null)
  const max = status.data?.max_seconds ?? 600

  const alive = useRef(true)
  useEffect(() => {
    alive.current = true
    return () => {
      alive.current = false
      recording.current?.cancel()
      request.current?.abort()
    }
  }, [])

  const transcribe = async (samples: Int16Array) => {
    const mine = ++attempt.current
    const controller = new AbortController()
    request.current = controller
    setPhase('transcribing')
    setError(null)
    const s = steps(alive)
    try {
      const audio = await toBase64(encodeWav(samples))
      s.check(undefined)
      if (attempt.current !== mine) return
      const reply = s.check(
        await api<{ text: string }>(`${dictationPath(workspace)}/transcriptions`, {
          method: 'POST',
          body: { audio_base64: audio, browser_locale: browserLocale() },
          signal: controller.signal,
        }),
      )
      if (attempt.current !== mine) return
      setUnsent(null)
      if (reply.text.trim()) onText(reply.text.trim())
      else setError(t('conversations.dictation.noSpeech'), true)
    } catch (e) {
      if (!s.ok() || attempt.current !== mine) return
      setUnsent(samples)
      const notReady = e instanceof ApiError && e.status === 503
      const downloading = e instanceof ApiError && e.code === 'dictation_local_downloading'
      setError(notReady ? errorText(e) : t('conversations.dictation.failed', { error: errorText(e) }), downloading)
      if (notReady) {
        shared.delete(workspace)
        status.reload()
      }
    } finally {
      if (attempt.current === mine) {
        request.current = null
        setPhase('idle')
      }
    }
  }

  const stop = () => {
    const r = recording.current
    recording.current = null
    if (!r) return
    const samples = r.stop()
    if (samples.length === 0) {
      setPhase('idle')
      setError(t('conversations.dictation.nothingRecorded'))
      return
    }
    void transcribe(samples)
  }
  const stopRef = useRef(stop)
  stopRef.current = stop

  useEffect(() => {
    if (phase !== 'recording') return
    const timer = setInterval(() => {
      const s = recording.current?.seconds() ?? 0
      setElapsed(s)
      if (s >= max) stopRef.current()
    }, 250)
    return () => clearInterval(timer)
  }, [phase, max])

  const local = status.data?.engine === 'local' ? status.data.local : null
  const downloading = local?.state === 'downloading'
  const needsConsent = local?.state === 'not_downloaded' || local?.state === 'failed'
  const waiting = phase === 'starting' || phase === 'recording'
  const reloadStatus = status.reload
  useEffect(() => {
    if (!downloading || !waiting) return
    const timer = setInterval(() => {
      if (document.visibilityState === 'hidden') return
      shared.delete(workspace)
      reloadStatus()
    }, PREPARING_POLL)
    return () => clearInterval(timer)
  }, [downloading, waiting, workspace, reloadStatus])

  const begin = async () => {
    const mine = ++attempt.current
    setAsking(false)
    setError(null)
    setUnsent(null)
    setPhase('starting')
    const warmed = local?.state !== 'ready'
    void api(`${dictationPath(workspace)}/warm`, { method: 'POST', body: {} })
      .then(() => {
        if (!warmed || !alive.current) return
        shared.delete(workspace)
        reloadStatus()
      })
      .catch(() => {})
    try {
      const r = await record(onFrame)
      if (!alive.current || attempt.current !== mine) {
        r.cancel()
        return
      }
      recording.current = r
      setElapsed(0)
      setPhase('recording')
    } catch (e) {
      if (attempt.current !== mine) return
      setPhase('idle')
      setError(
        e instanceof DOMException && e.name === 'NotAllowedError'
          ? t('conversations.dictation.micNotAllowed')
          : t('conversations.dictation.micFailed', { error: errorText(e) }),
      )
    }
  }

  const start = async () => {
    if (needsConsent) {
      setError(null)
      setAsking(true)
      return
    }
    await begin()
  }

  const cancel = () => {
    attempt.current++
    recording.current?.cancel()
    recording.current = null
    request.current?.abort()
    request.current = null
    setUnsent(null)
    setPhase('idle')
  }

  if (!status.data) return { controls: null, message: null }
  const unavailable =
    status.data.engine === ''
      ? status.data.reason
        ? codeText(status.data.reason_code, status.data.reason_params, status.data.reason)
        : t('conversations.dictation.notSetUp')
      : undefined

  const controls = (
    <IconButton
      size="sm"
      icon="mic"
      onClick={start}
      disabled={disabled || phase !== 'idle' || unavailable !== undefined}
      label={name?.label ?? t('conversations.dictation.dictate')}
      title={unavailable ?? name?.title}
    />
  )

  let message: ReactNode = null
  const preparing = downloading && waiting ? Math.round((local?.progress ?? 0) * 100) / 100 : undefined
  if (asking && local && needsConsent)
    message = (
      <Notice
        action={
          <>
            <Button size="sm" variant="ghost" onClick={() => setAsking(false)}>
              {t('common.cancel')}
            </Button>
            <Button size="sm" onClick={() => void begin()}>
              {t('conversations.dictation.consentGo')}
            </Button>
          </>
        }
      >
        {t('conversations.dictation.consent', { size: f.bytes(local.size_bytes) })}
      </Notice>
    )
  else if (error)
    message = (
      <Notice
        tone={problem?.quiet ? 'info' : 'danger'}
        action={
          unsent && (
            <Button size="sm" onClick={() => transcribe(unsent)}>
              {t('app.tryAgain')}
            </Button>
          )
        }
      >
        {error}
      </Notice>
    )
  else if (unavailable && !disabled) message = <p className="ui-dictation-progress">{unavailable}</p>
  const state: DictationState = {
    phase,
    elapsed,
    max,
    canStart: !disabled && phase === 'idle' && unavailable === undefined,
    start: () => void start(),
    stop,
    cancel,
    error,
    quiet: problem?.quiet ?? false,
    retry: unsent ? () => void transcribe(unsent) : undefined,
    consent:
      asking && local && needsConsent
        ? { size: local.size_bytes, accept: () => void begin(), decline: () => setAsking(false) }
        : undefined,
    preparing,
  }
  return { controls, message, unavailable, state }
}
