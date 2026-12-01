import { createContext, type ReactNode, useCallback, useContext, useEffect, useRef, useState } from 'react'
import { apiBytesResponse, errorText, speechPath } from '../api'
import { browserLocale, useT } from '../i18n'
import { onSessionChange, sameSession } from '../session'
import { IconButton } from '../ui/IconButton'
import { Notice } from '../ui/Notice'

type Speech = {
  enabled: boolean
  active: string | null
  error: { key: string; text: string } | null
  toggle: (key: string) => void
  cancel: (key: string) => void
}
const Context = createContext<Speech | null>(null)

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
    audio?: HTMLAudioElement
    url?: string
  } | null>(null)
  const stop = useCallback(() => {
    const job = current.current
    current.current = null
    job?.controller.abort()
    if (job?.audio) {
      job.audio.pause()
      job.audio.src = ''
    }
    if (job?.url) URL.revokeObjectURL(job.url)
    setActive(null)
  }, [])
  useEffect(() => {
    const off = onSessionChange(stop)
    return () => {
      off()
      stop()
    }
  }, [stop])
  useEffect(() => {
    if (current.current && (current.current.workspace !== workspace || current.current.conversation !== conversation))
      stop()
  }, [workspace, conversation, stop])
  useEffect(() => {
    if (!enabled) stop()
  }, [enabled, stop])
  const toggle = (key: string) => {
    const was = active === key
    stop()
    setError(null)
    if (was || !enabled || !conversation) return
    const match = /^(\d+)\.(\d+)$/.exec(key)
    if (!match) return
    const job = { key, workspace, conversation, controller: new AbortController() } as NonNullable<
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
            body: {
              conversation,
              entry: Number(match[1]),
              index: Number(match[2]),
              language,
              offset,
              digest,
            },
          })
          const bytes = await response.arrayBuffer()
          if (current.current !== job || !same()) return
          digest = response.headers.get('X-Speech-Digest') ?? ''
          const next = Number(response.headers.get('X-Speech-Next'))
          if (!digest || !Number.isSafeInteger(next) || (next !== 0 && next <= offset)) throw new Error('audio')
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
        if (current.current === job) stop()
      } catch (e) {
        if (current.current !== job || !same()) return
        stop()
        setError({ key, text: e instanceof Error && e.message === 'audio' ? 'audio' : errorText(e) })
      }
    })()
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
