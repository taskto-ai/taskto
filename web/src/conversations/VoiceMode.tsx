import { useCallback, useEffect, useRef, useState } from 'react'
import { ApiError, api, type DictationStatus, dictationPath, errorText } from '../api'
import { browserLocale, useT } from '../i18n'
import { onSessionChange } from '../session'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import { PaperPlane } from '../ui/PaperPlane'
import { Tooltip } from '../ui/Tooltip'
import { RecordingClock } from './RecordingClock'
import { encodeWav, type Recording, startRecording, toBase64 } from './recorder'
import { useSpeech } from './Speech'
import { VoiceActivity } from './vad'
import './VoiceMode.css'

type Phase =
  | 'idle'
  | 'starting'
  | 'listening'
  | 'transcribing'
  | 'confirm'
  | 'sending'
  | 'retry'
  | 'waiting'
  | 'speaking'
  | 'reopen'

const DISCARDABLE: Phase[] = ['starting', 'listening', 'transcribing', 'confirm', 'retry']

export function VoiceMode({
  workspace,
  base,
  disabled,
  onSent,
  permission,
}: {
  workspace: number
  base: string
  disabled: boolean
  onSent: () => void
  permission?: string
}) {
  const t = useT()
  const speech = useSpeech()
  const speechEnabled = Boolean(speech?.enabled)
  const speechRef = useRef(speech)
  speechRef.current = speech
  const permissionRef = useRef(permission)
  permissionRef.current = permission
  const prompt = useRef<string | null>(null)
  const seenPrompt = useRef<string | null>(null)
  const playback = useRef<string | null>(null)
  const replay = useRef<(() => void) | null>(null)
  const playbackRun = useRef(0)
  const reopen = useRef(false)
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const deadline = useRef<ReturnType<typeof setTimeout> | null>(null)
  const readyPlayback = useRef<(() => void) | null>(null)
  const followUp = useRef(false)
  const [elapsed, setElapsed] = useState(0)
  const [limit, setLimit] = useState(120)
  const clearReplyWait = useCallback(() => {
    if (timer.current !== null) clearTimeout(timer.current)
    if (deadline.current !== null) clearTimeout(deadline.current)
    timer.current = null
    deadline.current = null
    readyPlayback.current = null
  }, [])
  const disabledRef = useRef(disabled)
  disabledRef.current = disabled
  const [status, setStatus] = useState<DictationStatus | null>(null)
  const [phase, setPhase] = useState<Phase>('idle')
  const phaseRef = useRef(phase)
  phaseRef.current = phase
  const [text, setText] = useState('')
  const [problem, setProblem] = useState({ text: '', quiet: false })
  const error = problem.text
  const setError = useCallback((text: string, quiet = false) => setProblem({ text, quiet }), [])
  const generation = useRef(0)
  const recording = useRef<Recording | null>(null)
  const controller = useRef<AbortController | null>(null)
  const submission = useRef<{ content: string; request_id: string; browser_locale: string } | null>(null)

  useEffect(() => {
    void base
    let alive = true
    const cancel = () => {
      generation.current++
      reopen.current = false
      clearReplyWait()
      if (prompt.current) speechRef.current?.cancel(prompt.current)
      prompt.current = null
      if (playback.current) speechRef.current?.cancel(playback.current)
      playback.current = null
      recording.current?.cancel()
      recording.current = null
      controller.current?.abort()
      controller.current = null
    }
    const off = onSessionChange(() => {
      alive = false
      setStatus(null)
      cancel()
      submission.current = null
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
  }, [workspace, base, clearReplyWait, setError])

  const listening = phase === 'listening'
  useEffect(() => {
    if (!listening) return
    const tick = setInterval(() => setElapsed(recording.current?.seconds() ?? 0), 250)
    return () => clearInterval(tick)
  }, [listening])

  const discard = useCallback(() => {
    generation.current++
    reopen.current = false
    clearReplyWait()
    if (playback.current) speechRef.current?.cancel(playback.current)
    playback.current = null
    recording.current?.cancel()
    recording.current = null
    controller.current?.abort()
    controller.current = null
    submission.current = null
    setText('')
    setError('')
    setPhase('idle')
  }, [clearReplyWait, setError])
  useEffect(() => {
    if (
      !permission &&
      disabled &&
      (phase === 'starting' || phase === 'listening' || phase === 'transcribing' || phase === 'speaking')
    )
      discard()
  }, [disabled, discard, phase, permission])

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
        setError(t('conversations.dictation.noSpeech'), true)
        setPhase(followUp ? 'confirm' : 'idle')
        return
      }
      const words = result.text.trim()
      if (followUp && /^(send|enviar)[.!?]*$/iu.test(words)) {
        void send()
        return
      }
      setText(followUp ? `${text} ${words}` : words)
      setPhase('confirm')
    } catch (e) {
      if (generation.current !== id) return
      setError(errorText(e), e instanceof ApiError && e.code === 'dictation_local_downloading')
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
  const start = async (confirming = false) => {
    if (
      disabled ||
      permissionRef.current ||
      (confirming ? phase !== 'confirm' || submission.current !== null : phase !== 'idle') ||
      !status?.engine
    )
      return
    followUp.current = confirming
    const id = ++generation.current
    setError('')
    setPhase('starting')
    const longest = Math.min(confirming ? 10 : 120, status.max_seconds ?? 120)
    setLimit(longest)
    setElapsed(0)
    const vad = new VoiceActivity(0.02, 1.2, longest)
    let ended = false
    try {
      const r = await startRecording((frame, rate) => {
        if (vad.push(frame, rate)) {
          ended = true
          if (recording.current) void finish(id, confirming)
        }
      })
      if (generation.current !== id) {
        r.cancel()
        return
      }
      recording.current = r
      setPhase('listening')
      if (ended) void finish(id, confirming)
    } catch (e) {
      if (generation.current === id) {
        setError(errorText(e))
        setPhase(confirming ? 'confirm' : 'idle')
      }
    }
  }
  const send = async () => {
    if (disabled || permissionRef.current || !text.trim()) return
    const id = generation.current
    const c = new AbortController()
    controller.current = c
    submission.current ??= {
      content: text,
      request_id: globalThis.crypto?.randomUUID?.() ?? `${Date.now()}-${Math.random().toString(36).slice(2)}`,
      browser_locale: browserLocale(),
    }
    const body = submission.current
    setPhase('sending')
    setError('')
    try {
      const result = await api<{ submission_id: number }>(`${base}/messages`, {
        method: 'POST',
        signal: c.signal,
        body,
      })
      if (generation.current !== id) return
      submission.current = null
      setText('')
      setPhase('waiting')
      onSent()
      deadline.current = setTimeout(() => {
        if (generation.current !== id) return
        clearReplyWait()
        c.abort()
        setError(t('conversations.voice.replyTimeout'))
        setPhase('idle')
      }, 5 * 60_000)
      void waitForReply(result.submission_id, id, c)
    } catch (e) {
      if (generation.current === id) {
        setError(errorText(e))
        setPhase('retry')
      }
    }
  }
  const playReply = async (key: string, id: number, c: AbortController) => {
    if (generation.current !== id || c.signal.aborted) return
    if (permissionRef.current) {
      readyPlayback.current = () => void playReply(key, id, c)
      return
    }
    clearReplyWait()
    const player = speechRef.current
    if (!player?.enabled) {
      setPhase('idle')
      return
    }
    playback.current = key
    const run = ++playbackRun.current
    replay.current = () => void playReply(key, id, c)
    setPhase('speaking')
    const result = await player.play(key)
    if (generation.current !== id || playback.current !== key || playbackRun.current !== run) return
    playback.current = null
    setPhase(result === 'completed' ? 'reopen' : 'idle')
  }
  const waitForReply = async (submissionId: number, id: number, c: AbortController) => {
    try {
      const reply = await api<{ status: 'pending' | 'no_reply' | 'ready'; entry?: number; index?: number }>(
        `${base}/submissions/${submissionId}/reply`,
        { signal: c.signal },
      )
      if (generation.current !== id || c.signal.aborted) return
      if (reply.status === 'pending') {
        timer.current = setTimeout(() => void waitForReply(submissionId, id, c), 1000)
        return
      }
      if (
        reply.status !== 'ready' ||
        reply.entry === undefined ||
        reply.index === undefined ||
        !speechRef.current?.enabled
      ) {
        clearReplyWait()
        setPhase('idle')
        return
      }
      clearReplyWait()
      const key = `${reply.entry}.${reply.index}`
      const play = () => {
        void playReply(key, id, c)
      }
      if (disabledRef.current || permissionRef.current) readyPlayback.current = play
      else play()
    } catch (e) {
      if (generation.current !== id || c.signal.aborted) return
      clearReplyWait()
      setError(errorText(e))
      setPhase('idle')
    }
  }
  useEffect(() => {
    if (!disabled && !permission) readyPlayback.current?.()
  }, [disabled, permission])
  useEffect(() => {
    if (phase === 'reopen' && !disabled && !permission) {
      setPhase('idle')
    }
  }, [phase, disabled, permission])
  useEffect(() => {
    if (phase === 'reopen') reopen.current = true
    if (phase === 'idle' && reopen.current && !disabled && !permission) {
      reopen.current = false
      void start()
    }
  })
  useEffect(() => {
    if (prompt.current) speechRef.current?.cancel(prompt.current)
    prompt.current = null
    if (!permission) {
      seenPrompt.current = null
      return
    }
    if (phaseRef.current === 'starting' || phaseRef.current === 'listening' || phaseRef.current === 'transcribing') {
      generation.current++
      recording.current?.cancel()
      recording.current = null
      controller.current?.abort()
      controller.current = null
      reopen.current = !followUp.current && phaseRef.current !== 'transcribing'
      setPhase(followUp.current ? 'confirm' : 'idle')
    }
    if (playback.current) {
      const key = playback.current
      playback.current = null
      speechRef.current?.cancel(key)
      readyPlayback.current = replay.current
      setPhase('waiting')
    }
    const player = speechRef.current
    if (seenPrompt.current !== permission && speechEnabled && player) {
      seenPrompt.current = permission
      const key = `permission:${permission}`
      prompt.current = key
      void player.play(key).then(() => {
        if (prompt.current === key) prompt.current = null
      })
    }
    return () => {
      if (prompt.current) speechRef.current?.cancel(prompt.current)
      prompt.current = null
    }
  }, [permission, speechEnabled])
  let host = ''
  try {
    host = new URL(status?.settings.api.base_url ?? '').host
  } catch {
    /* no configured API */
  }
  const busy = disabled || Boolean(permission)
  const privacy =
    status?.engine === 'api'
      ? t('conversations.voice.apiPrivacy', { host })
      : status?.engine === 'local'
        ? t('conversations.voice.localPrivacy')
        : status?.engine
          ? t('conversations.voice.addonPrivacy', { engine: status.engine })
          : ''
  return (
    <section className="ui-voice-panel" aria-label={t('conversations.voice.panel')}>
      {phase === 'idle' && status?.engine && <p>{t('conversations.voice.description')}</p>}
      {!status?.engine && status && <Notice>{t('conversations.dictation.notSetUp')}</Notice>}
      {permission && <Notice>{t('conversations.voice.permissionPending')}</Notice>}
      {error && <Notice tone={problem.quiet ? 'info' : 'danger'}>{error}</Notice>}
      <div className="ui-voice-state" hidden={phase === 'idle'}>
        {(phase === 'waiting' || phase === 'reopen') && <PaperPlane />}
        <p role="status">
          {phase === 'starting' && t('conversations.voice.starting')}
          {phase === 'listening' && t('conversations.voice.listening')}
          {phase === 'transcribing' && t('conversations.dictation.transcribing')}
          {phase === 'sending' && t('conversations.voice.sending')}
          {(phase === 'waiting' || phase === 'reopen') && t('conversations.agentWorking')}
          {phase === 'speaking' && t('conversations.voice.playing')}
        </p>
        {listening && <RecordingClock elapsed={elapsed} max={limit} />}
      </div>
      {listening && followUp.current && <p>{t('conversations.voice.confirmHint')}</p>}
      {phase === 'retry' && <p>{t('conversations.voice.retryHint')}</p>}
      {(phase === 'confirm' || phase === 'retry') && (
        <p className="ui-voice-transcript" dir="auto">
          {text}
        </p>
      )}
      <div className="ui-voice-actions">
        {phase === 'idle' && (
          <Button onClick={() => void start()} disabled={busy || !status?.engine}>
            {t('conversations.voice.record')}
          </Button>
        )}
        {listening && (
          <Button variant="primary" onClick={() => void finish(generation.current, followUp.current)}>
            {t('conversations.voice.finish')}
          </Button>
        )}
        {phase === 'retry' && (
          <Button variant="primary" onClick={() => void send()} disabled={busy}>
            {t('conversations.voice.retrySend')}
          </Button>
        )}
        {phase === 'confirm' && (
          <>
            <Button variant="primary" onClick={() => void send()} disabled={busy}>
              {t('conversations.voice.send')}
            </Button>
            <Tooltip content={t('conversations.voice.addMoreHint')} describes>
              <Button onClick={() => void start(true)} disabled={busy}>
                {t('conversations.voice.addMore')}
              </Button>
            </Tooltip>
          </>
        )}
        {phase === 'speaking' && <Button onClick={discard}>{t('conversations.voice.stop')}</Button>}
        {(phase === 'waiting' || phase === 'reopen') && (
          <Button onClick={discard}>{t('conversations.voice.stopWaiting')}</Button>
        )}
        {DISCARDABLE.includes(phase) && <Button onClick={discard}>{t('conversations.voice.discard')}</Button>}
      </div>
      {privacy && <p className="ui-voice-footnote">{privacy}</p>}
    </section>
  )
}
