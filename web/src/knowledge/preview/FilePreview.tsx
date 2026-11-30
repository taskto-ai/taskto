import { useEffect, useRef, useState } from 'react'
import { apiBytes, forAccount } from '../../api'
import { useFormat, useT } from '../../i18n'
import { sameSession, sessionUser } from '../../session'
import { Notice } from '../../ui/Notice'
import { Skeleton } from '../../ui/Skeleton'
import { isSlides } from '../docs'
import { renderDocx } from './docx'
import { PreviewFrame } from './PreviewFrame'
import { readDeck, renderDeck } from './pptx'
import './preview.css'

export const MAX_PREVIEW_BYTES = 20 * 1000 * 1000

type State = { phase: 'loading' } | { phase: 'tooLarge' } | { phase: 'failed' } | { phase: 'ready'; bytes: ArrayBuffer }

export interface FilePreviewProps {
  src: string
  name: string
  size: number
}

export function FilePreview({ src, name, size }: FilePreviewProps) {
  const t = useT()
  const f = useFormat()
  const tooLarge = size > MAX_PREVIEW_BYTES
  const [state, setState] = useState<State>({ phase: 'loading' })
  const [drawn, setDrawn] = useState(false)
  const covers = useRef<string[] | null>([])

  useEffect(() => {
    covers.current = []
    const release = () => {
      const held = covers.current ?? []
      covers.current = null
      for (const url of held) URL.revokeObjectURL(url)
    }
    setDrawn(false)
    if (tooLarge) {
      setState({ phase: 'tooLarge' })
      return release
    }
    setState({ phase: 'loading' })
    const controller = new AbortController()
    const same = sameSession()
    const account = sessionUser()
    apiBytes(src, { signal: controller.signal, ...(account === null ? {} : { headers: forAccount(account) }) })
      .then((bytes) => {
        if (controller.signal.aborted || !same()) return
        setState(bytes.byteLength > MAX_PREVIEW_BYTES ? { phase: 'tooLarge' } : { phase: 'ready', bytes })
      })
      .catch(() => {
        if (!controller.signal.aborted && same()) setState({ phase: 'failed' })
      })
    return () => {
      controller.abort()
      release()
    }
  }, [src, tooLarge])

  if (state.phase === 'tooLarge') {
    return <Notice tone="neutral">{t('knowledge.preview.tooLarge', { size: f.bytes(MAX_PREVIEW_BYTES) })}</Notice>
  }
  if (state.phase === 'failed') return <Notice tone="warning">{t('knowledge.preview.failed')}</Notice>
  const { bytes } = state.phase === 'ready' ? state : { bytes: null }
  return (
    <div className="kb-preview" aria-busy={!drawn}>
      {!drawn && (
        <div className="kb-preview-loading" role="status" aria-label={t('knowledge.preview.loading')}>
          <Skeleton width="60%" />
          <Skeleton shape="block" height="12rem" />
        </div>
      )}
      {bytes && (
        <PreviewFrame
          key={src}
          title={t('knowledge.preview.label', { name })}
          render={(body) => {
            if (!isSlides(name)) return renderDocx(bytes, body)
            return readDeck(bytes).then((deck) => {
              renderDeck(
                deck,
                body,
                name,
                {
                  slide: (n, title) => t('knowledge.preview.slide', { n, title }),
                  untitled: t('knowledge.preview.untitled'),
                  notes: t('knowledge.preview.notes'),
                  cover: t('knowledge.preview.cover'),
                  outline: t('knowledge.preview.outlineNote'),
                  cut: t('knowledge.preview.cut'),
                },
                (url) => {
                  if (covers.current) covers.current.push(url)
                  else URL.revokeObjectURL(url)
                },
              )
            })
          }}
          onRendered={() => setDrawn(true)}
          onFailed={() => setState({ phase: 'failed' })}
          hidden={!drawn}
        />
      )}
    </div>
  )
}
