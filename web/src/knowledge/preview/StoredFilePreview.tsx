import { useEffect, useState } from 'react'
import { useFormat, useT } from '../../i18n'
import { browserLogin } from '../../offline/pendingSignOut'
import { onSessionChange, sameSession, sessionUser } from '../../session'
import { ButtonLink } from '../../ui/Button'
import { Icon } from '../../ui/Icon'
import { Notice } from '../../ui/Notice'
import { Skeleton } from '../../ui/Skeleton'
import { isAudio, isImage, isSlides, isSpreadsheet, isVideo, isWord } from '../docs'
import { MAX_PREVIEW_BYTES, readPreviewBytes } from './bytes'
import { FilePreview } from './FilePreview'
import { PdfPreview } from './PdfPreview'
import { rasterType } from './raster'
import './preview.css'

const MAX_TEXT_BYTES = 512 * 1024
const TEXT_FILE = /\.(txt|text|log|csv|tsv|json|jsonl|yaml|yml|toml|ini|xml)$/i

export interface StoredFilePreviewProps {
  name: string
  size: number
  src: string
  downloadUrl: string
  versioned?: boolean
}

export function StoredFilePreview({ name, size, src, downloadUrl, versioned }: StoredFilePreviewProps) {
  const t = useT()
  const f = useFormat()
  const label = t('knowledge.preview.label', { name })
  const props = { src, size, label }
  const key = JSON.stringify([src, name, size])
  const lastDot = name.lastIndexOf('.')
  const extension = lastDot > 0 ? name.slice(lastDot + 1) : ''
  const pdf = extension.toLowerCase() === 'pdf'
  return (
    <section className="kb-file" aria-label={label}>
      {isImage(name) || isAudio(name) || isVideo(name) ? (
        <NativePreview key={key} {...props} name={name} />
      ) : isWord(name) || isSlides(name) || isSpreadsheet(name) ? (
        <FilePreview key={key} src={src} size={size} name={name} />
      ) : pdf || TEXT_FILE.test(name) ? (
        <BufferedPreview key={key} {...props} pdf={pdf} />
      ) : (
        <div className="kb-preview-details">
          <Icon name="file" size={24} />
          <div>
            <p className="kb-preview-name">{name}</p>
            <p className="kb-preview-note">{t('knowledge.preview.unavailable')}</p>
          </div>
        </div>
      )}
      <div className="kb-file-download">
        <ButtonLink plain href={downloadUrl} download icon="down">
          {t('knowledge.doc.download')}
        </ButtonLink>
        <span className="kb-preview-note">{[extension.toUpperCase(), f.bytes(size)].filter(Boolean).join(' · ')}</span>
      </div>
      {versioned === false && <p className="kb-preview-note">{t('knowledge.notVersioned')}</p>}
    </section>
  )
}

type PreviewSource = { src: string; size: number; label: string }

function useUnavailable() {
  return useT()('knowledge.preview.unavailable')
}

function NativePreview({ src, size, label, name }: PreviewSource & { name: string }) {
  const unavailable = useUnavailable()
  const [failed, setFailed] = useState(false)
  const [loaded, setLoaded] = useState(false)
  const [unsupported, setUnsupported] = useState(false)
  const [imageURL, setImageURL] = useState<string | null>(null)
  const [ended, setEnded] = useState(false)
  const [login] = useState(() => {
    const current = browserLogin()
    return current && current.user === sessionUser() ? current : null
  })
  const image = isImage(name)
  useEffect(() => {
    const controller = new AbortController()
    const same = sameSession()
    let url: string | null = null
    const unsubscribe = onSessionChange(() => {
      controller.abort()
      setEnded(true)
    })
    if (image && size <= MAX_PREVIEW_BYTES) {
      readPreviewBytes(src, controller.signal, MAX_PREVIEW_BYTES).then(
        (bytes) => {
          if (controller.signal.aborted || !same()) return
          const type = bytes && rasterType(bytes)
          if (!bytes || !type) {
            setUnsupported(true)
            return
          }
          url = URL.createObjectURL(new Blob([bytes], { type }))
          setImageURL(url)
        },
        () => {
          if (!controller.signal.aborted && same()) setFailed(true)
        },
      )
    }
    return () => {
      unsubscribe()
      controller.abort()
      if (url) URL.revokeObjectURL(url)
    }
  }, [src, size, image])
  if (failed || ended) return <PreviewFailed />
  if (unsupported) return <p className="kb-preview-note">{unavailable}</p>
  if (image) {
    if (size > MAX_PREVIEW_BYTES) return <PreviewTooLarge limit={MAX_PREVIEW_BYTES} />
    return (
      <div className="kb-preview-image-box" aria-busy={!loaded}>
        {!loaded && <PreviewLoading />}
        {imageURL && (
          <img
            className="kb-preview-image"
            alt={label}
            hidden={!loaded}
            onLoad={() => setLoaded(true)}
            onError={() => setFailed(true)}
            src={imageURL}
          />
        )}
      </div>
    )
  }
  if (!login) return <PreviewFailed />
  const separator = src.includes('?') ? '&' : '?'
  const boundSrc = `${src}${separator}preview_user=${encodeURIComponent(login.user)}&preview_session=${encodeURIComponent(login.session)}`
  const props = { src: boundSrc, onError: () => setFailed(true) }
  return isVideo(name) ? (
    <video className="kb-media" controls preload="metadata" aria-label={label} {...props} />
  ) : (
    <audio className="kb-media" controls preload="metadata" aria-label={label} {...props} />
  )
}

function BufferedPreview({ src, size, label, pdf }: PreviewSource & { pdf: boolean }) {
  const [result, setResult] = useState<ArrayBuffer | 'loading' | 'failed' | null>('loading')
  const limit = pdf ? MAX_PREVIEW_BYTES : MAX_TEXT_BYTES
  useEffect(() => {
    if (size > limit) return
    const controller = new AbortController()
    const same = sameSession()
    readPreviewBytes(src, controller.signal, limit).then(
      (bytes) => {
        if (!controller.signal.aborted && same()) setResult(bytes)
      },
      () => {
        if (!controller.signal.aborted && same()) setResult('failed')
      },
    )
    return () => controller.abort()
  }, [src, size, limit])
  if (size > limit || result === null) return <PreviewTooLarge limit={limit} />
  if (result === 'loading') return <PreviewLoading />
  if (result === 'failed') return <PreviewFailed />
  if (pdf) return <PdfPreview bytes={result} label={label} loading={<PreviewLoading />} failed={<PreviewFailed />} />
  return <TextPreview bytes={result} />
}

function TextPreview({ bytes }: { bytes: ArrayBuffer }) {
  const t = useT()
  let value: string
  try {
    value = new TextDecoder('utf-8', { fatal: true }).decode(bytes)
  } catch {
    return <PreviewFailed />
  }
  if (value.includes('\0')) return <PreviewFailed />
  if (!value.trim()) return <p className="kb-preview-note">{t('knowledge.preview.empty')}</p>
  return <pre className="kb-preview-text">{value}</pre>
}

function PreviewLoading() {
  const t = useT()
  return (
    <div role="status" aria-label={t('knowledge.preview.loading')}>
      <Skeleton shape="block" height="12rem" />
    </div>
  )
}

function PreviewTooLarge({ limit }: { limit: number }) {
  const t = useT()
  const f = useFormat()
  return <Notice tone="neutral">{t('knowledge.preview.tooLarge', { size: f.bytes(limit) })}</Notice>
}

function PreviewFailed() {
  const t = useT()
  return <Notice tone="warning">{t('knowledge.preview.failed')}</Notice>
}
