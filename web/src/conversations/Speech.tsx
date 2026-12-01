import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from 'react'
import { api, apiBytesResponse, errorText, type SpeechStatus, speechPath } from '../api'
import { browserLocale, useT } from '../i18n'
import { useLoad } from '../load'
import { onSessionChange, sameSession } from '../session'
import { IconButton } from '../ui/IconButton'
import { Notice } from '../ui/Notice'

export type PlaybackResult = 'completed' | 'cancelled' | 'failed'

type Speech = {
  enabled: boolean
  active: string | null
  error: { key: string; text: string } | null
  play: (key: string) => Promise<PlaybackResult>
  toggle: (key: string) => void
  cancel: (key: string) => void
}
const Context = createContext<Speech | null>(null)

export function SpeechScope({
  workspace,
  conversation,
  children,
}: {
  workspace: number
  conversation?: number
  children: ReactNode
}) {
  const [session, setSession] = useState(0)
  useEffect(() => onSessionChange(() => setSession((n) => n + 1)), [])
  const speech = useLoad(() => api<SpeechStatus>(speechPath(workspace)), [workspace, session])
  return (
    <SpeechProvider workspace={workspace} conversation={conversation} enabled={Boolean(speech.data?.engine)}>
      {children}
    </SpeechProvider>
  )
}

export function useSpeech() {
  return useContext(Context)
}

export function SpeechProvider({
  workspace,
  conversation,
  enabled,
  children,
}: {
  workspace: number
  conversation?: number
  enabled: boolean
  children: ReactNode
}) {
  const [active, setActive] = useState<string | null>(null)
  const [error, setError] = useState<{ key: string; text: string } | null>(null)
  const current = useRef<{
    key: string
    workspace: number
    conversation: number
    controller: AbortController
    settle: (result: PlaybackResult) => void
    audio?: HTMLAudioElement
    url?: string
  } | null>(null)
  const stop = useCallback((result: PlaybackResult = 'cancelled') => {
    const job = current.current
    current.current = null
    job?.settle(result)
    job?.controller.abort()
    if (job?.audio) {
      job.audio.pause()
      job.audio.src = ''
    }
    if (job?.url) URL.revokeObjectURL(job.url)
    setActive(null)
  }, [])
  useLayoutEffect(() => {
    const off = onSessionChange(() => {
      stop()
      setError(null)
    })
    return () => {
      off()
      stop()
    }
  }, [stop])
  const identity = useRef({ workspace, conversation })
  useLayoutEffect(() => {
    const job = current.current
    if (job && (!enabled || job.workspace !== workspace || job.conversation !== conversation)) stop()
    if (identity.current.workspace !== workspace || identity.current.conversation !== conversation) {
      identity.current = { workspace, conversation }
      setError(null)
    }
  }, [workspace, conversation, enabled, stop])
  const play = (key: string): Promise<PlaybackResult> => {
    stop()
    setError(null)
    const match = /^(\d+)\.(\d+)$/.exec(key)
    const permission = key.startsWith('permission:') ? key.slice('permission:'.length) : ''
    if (!enabled || !conversation || (!match && !permission)) return Promise.resolve('cancelled')
    let settle!: (result: PlaybackResult) => void
    const result = new Promise<PlaybackResult>((resolve) => {
      settle = resolve
    })
    const job = { key, workspace, conversation, controller: new AbortController(), settle } as NonNullable<
      typeof current.current
    >
    current.current = job
    setActive(key)
    const same = sameSession()
    const language = browserLocale()
    void (async () => {
      try {
        let offset = 0
        let digest = ''
        do {
          const response = await apiBytesResponse(`${speechPath(workspace)}/synthesis`, {
            method: 'POST',
            signal: job.controller.signal,
            ...(offset === 0 ? { headers: { 'X-Speech-Parts': '1' } } : {}),
            body: {
              conversation,
              ...(match ? { entry: Number(match[1]), index: Number(match[2]) } : { permission }),
              language,
              ...(offset === 0 ? {} : { offset, digest }),
            },
          })
          const bytes = await response.arrayBuffer()
          if (current.current !== job || !same()) return
          const nextHeader = response.headers.get('X-Speech-Next')
          const partDigest = response.headers.get('X-Speech-Digest')
          const next = Number(nextHeader)
          const legacy = offset === 0 && nextHeader === null && partDigest === null
          if (
            !legacy &&
            (!partDigest || nextHeader === null || !Number.isSafeInteger(next) || (next !== 0 && next <= offset))
          )
            throw new Error('audio')
          digest = partDigest ?? ''
          job.url = URL.createObjectURL(new Blob([bytes], { type: 'audio/wav' }))
          job.audio = new Audio(job.url)
          await new Promise<void>((resolve, reject) => {
            const audio = job.audio
            if (!audio) return reject(new Error('Audio unavailable'))
            audio.onended = () => resolve()
            audio.onerror = () => reject(new Error('audio'))
            job.controller.signal.addEventListener('abort', () => resolve(), { once: true })
            void audio.play().catch(reject)
          })
          if (current.current !== job || !same()) return
          URL.revokeObjectURL(job.url)
          job.url = undefined
          job.audio = undefined
          offset = next
        } while (offset !== 0)
        if (current.current === job) stop('completed')
      } catch (e) {
        if (current.current !== job || !same()) return
        stop('failed')
        setError({ key, text: e instanceof Error && e.message === 'audio' ? 'audio' : errorText(e) })
      }
    })()
    return result
  }
  const toggle = (key: string) => {
    if (current.current?.key === key) stop()
    else void play(key)
  }
  const cancel = useCallback(
    (key: string) => {
      if (current.current?.key === key) stop()
    },
    [stop],
  )
  return (
    <Context.Provider
      value={{
        enabled,
        play,
        active,
        error,
        toggle,
        cancel,
      }}
    >
      {children}
    </Context.Provider>
  )
}

export function SpeakButton({ messageKey, text }: { messageKey: string; text: string }) {
  const speech = useContext(Context)
  const t = useT()
  const cancel = speech?.cancel
  useEffect(() => () => cancel?.(messageKey), [messageKey, cancel])
  if (!speech?.enabled || !/^\d+\.\d+$/.test(messageKey) || !text) return null
  return (
    <>
      <IconButton
        size="sm"
        icon={speech.active === messageKey ? 'stop' : 'play'}
        label={speech.active === messageKey ? t('conversations.voice.stop') : t('conversations.voice.play')}
        onClick={() => speech.toggle(messageKey)}
      />
      {speech.active === null && speech.error?.key === messageKey && (
        <Notice tone="danger">
          {speech.error.text === 'audio' ? t('conversations.voice.failed') : speech.error.text}
        </Notice>
      )}
    </>
  )
}
