import { useCallback, useEffect, useRef, useState } from 'react'
import { ApiError, api, type DictationStatus, dictationPath, errorText } from '../api'
import { browserLocale, useT } from '../i18n'
import { onSessionChange } from '../session'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import { encodeWav, type Recording, startRecording, toBase64 } from './recorder'
import { VoiceActivity } from './vad'
import './VoiceMode.css'

type Phase = 'idle' | 'starting' | 'listening' | 'transcribing' | 'confirm' | 'sending'

export function VoiceMode({
  workspace,
  base,
  disabled,
  onSent,
}: {
  workspace: number
  base: string
  disabled: boolean
  onSent: () => void
}) {
  const t = useT()
  const [status, setStatus] = useState<DictationStatus | null>(null)
  const [phase, setPhase] = useState<Phase>('idle')
  const [text, setText] = useState('')
  const [error, setError] = useState('')
  const generation = useRef(0)
  const recording = useRef<Recording | null>(null)
  const controller = useRef<AbortController | null>(null)
  const requestId = useRef<string | null>(null)

  useEffect(() => {
    void base
    let alive = true
    const cancel = () => {
      generation.current++
      recording.current?.cancel()
      recording.current = null
      controller.current?.abort()
      controller.current = null
    }
    const off = onSessionChange(() => {
      alive = false
      setStatus(null)
      cancel()
      setText('')
      setPhase('idle')
    })
    void api<DictationStatus>(dictationPath(workspace))
      .then((s) => {
        if (alive) setStatus(s)
      })
      .catch((e) => {
        if (alive) setError(errorText(e))
      })
    return () => {
      alive = false
      off()
      cancel()
    }
  }, [workspace, base])

  const discard = useCallback(() => {
    generation.current++
    recording.current?.cancel()
    recording.current = null
    controller.current?.abort()
    controller.current = null
    requestId.current = null
    setText('')
    setError('')
    setPhase('idle')
  }, [])
  useEffect(() => {
    if (disabled && (phase === 'starting' || phase === 'listening' || phase === 'transcribing')) discard()
  }, [disabled, discard, phase])

  const finish = async (id: number, followUp = false) => {
    const r = recording.current
    if (!r || !status?.engine || generation.current !== id) return
    recording.current = null
    const samples = r.stop()
    if (!samples.length) {
      setPhase(followUp ? 'confirm' : 'idle')
      setError(t('conversations.dictation.nothingRecorded'))
      return
    }
    setPhase('transcribing')
    const c = new AbortController()
    controller.current = c
    try {
      const audio = await toBase64(encodeWav(samples))
      if (generation.current !== id) return
      const result = await api<{ text: string }>(`${dictationPath(workspace)}/transcriptions`, {
        method: 'POST',
        signal: c.signal,
        body: {
          audio_base64: audio,
          browser_locale: browserLocale(),
          expected_destination: {
            engine: status.engine,
            base_url: status.settings.api.base_url,
          },
        },
      })
      if (generation.current !== id) return
      if (!result.text.trim()) {
        setError(t('conversations.dictation.noSpeech'))
        setPhase(followUp ? 'confirm' : 'idle')
        return
      }
      const words = result.text.trim()
      if (followUp && /^(send|enviar)[.!?]*$/iu.test(words)) {
        setPhase('confirm')
        void send(text)
        return
      }
      setText(followUp ? `${text} ${words}` : words)
      setPhase('confirm')
    } catch (e) {
      if (generation.current !== id) return
      setError(errorText(e))
      if (e instanceof ApiError && e.code === 'dictation_destination_changed') {
        setStatus(null)
        const updated = await api<DictationStatus>(dictationPath(workspace), {
          signal: c.signal,
        }).catch(() => null)
        if (generation.current !== id) return
        setStatus(updated)
      }
      setPhase(followUp ? 'confirm' : 'idle')
    }
  }
  const start = async (followUp = false) => {
    if (disabled || (followUp ? phase !== 'confirm' : phase !== 'idle') || !status?.engine) return
    const id = ++generation.current
    setError('')
    setPhase('starting')
    const vad = new VoiceActivity(0.02, 1.2, Math.min(120, status?.max_seconds ?? 120))
    let ended = false
    try {
      const r = await startRecording((frame, rate) => {
        if (vad.push(frame, rate)) {
          ended = true
          if (recording.current) void finish(id, followUp)
        }
      })
      if (generation.current !== id) {
        r.cancel()
        return
      }
      recording.current = r
      setPhase('listening')
      if (ended) void finish(id, followUp)
    } catch (e) {
      if (generation.current === id) {
        setError(errorText(e))
        setPhase(followUp ? 'confirm' : 'idle')
      }
    }
  }
  const send = async (content = text) => {
    if (disabled || !content.trim()) return
    const id = generation.current
    const c = new AbortController()
    controller.current = c
    requestId.current ??= globalThis.crypto?.randomUUID?.() ?? `${Date.now()}-${Math.random().toString(36).slice(2)}`
    setPhase('sending')
    setError('')
    try {
      await api(`${base}/messages`, {
        method: 'POST',
        signal: c.signal,
        body: {
          content,
          request_id: requestId.current,
          browser_locale: browserLocale(),
        },
      })
      if (generation.current !== id) return
      requestId.current = null
      setText('')
      setPhase('idle')
      onSent()
    } catch (e) {
      if (generation.current === id) {
        setError(errorText(e))
        setPhase('confirm')
      }
    }
  }
  const followUp = useRef(false)
  let host = ''
  try {
    host = new URL(status?.settings.api.base_url ?? '').host
  } catch {
    /* no configured API */
  }
  return (
    <section className="ui-voice-panel" aria-label={t('conversations.voice.panel')}>
      <strong>{t('conversations.voice.panel')}</strong>
      <p>{t('conversations.voice.description')}</p>
      {status?.engine && (
        <p>
          {status.engine === 'api'
            ? t('conversations.voice.apiPrivacy', { host })
            : status.engine === 'local'
              ? t('conversations.voice.localPrivacy')
              : t('conversations.voice.addonPrivacy', {
                  engine: status.engine,
                })}
        </p>
      )}
      {!status?.engine && status && <Notice>{t('conversations.dictation.notSetUp')}</Notice>}
      {error && <Notice tone="danger">{error}</Notice>}
      <p role="status">
        {phase === 'starting' && t('conversations.voice.starting')}
        {phase === 'listening' && t('conversations.voice.listening')}
        {phase === 'transcribing' && t('conversations.dictation.transcribing')}
        {phase === 'sending' && t('conversations.voice.sending')}
      </p>
      {phase === 'confirm' && (
        <p className="ui-voice-transcript" dir="auto">
          {text}
        </p>
      )}
      <div className="ui-voice-actions">
        {phase === 'idle' && (
          <Button
            onClick={() => {
              followUp.current = false
              void start()
            }}
            disabled={disabled || !status?.engine}
          >
            {t('conversations.voice.record')}
          </Button>
        )}
        {phase === 'listening' && (
          <Button onClick={() => void finish(generation.current, followUp.current)}>
            {t('conversations.voice.finish')}
          </Button>
        )}
        {phase === 'confirm' && (
          <>
            <Button variant="primary" onClick={() => void send()} disabled={disabled}>
              {t('conversations.voice.send')}
            </Button>
            <Button
              onClick={() => {
                followUp.current = true
                void start(true)
              }}
              disabled={disabled}
            >
              {t('conversations.voice.confirmByVoice')}
            </Button>
          </>
        )}
        {phase !== 'idle' && phase !== 'sending' && (
          <Button onClick={discard}>{t('conversations.voice.discard')}</Button>
        )}
      </div>
    </section>
  )
}
