import { type ReactNode, useEffect, useState } from 'react'
import { useFormat, useT } from '../../i18n'
import type { LinkHandler } from '../../markdown'
import { REDUCED_MOTION, useMediaQuery } from '../../media'
import { browserLogin } from '../../offline/pendingSignOut'
import { onSessionChange, sameSession, sessionUser } from '../../session'
import { MAX_SVG_BYTES } from '../../svg/drawableSvg'
import { SvgPicture } from '../../svg/SvgPicture'
import { ButtonLink } from '../../ui/Button'
import { Details } from '../../ui/Details'
import { Icon } from '../../ui/Icon'
import { Notice } from '../../ui/Notice'
import { Skeleton } from '../../ui/Skeleton'
import { isAudio, isImage, isSlides, isSpreadsheet, isSvg, isVideo, isWord } from '../docs'
import { MAX_PREVIEW_BYTES, readPreviewBytes } from './bytes'
import { FilePreview } from './FilePreview'
import { HtmlPreview } from './HtmlPreview'
import { PdfPreview } from './PdfPreview'
import { firstFrame, readPicture } from './picture'
import './preview.css'

const BUFFERED_LIMITS = { pdf: MAX_PREVIEW_BYTES, svg: MAX_SVG_BYTES, text: 512 * 1024 }
const TEXT_FILE = /\.(txt|text|log|csv|tsv|json|jsonl|yaml|yml|toml|ini|xml)$/i

export interface StoredFilePreviewProps {
  name: string
  size: number
  src: string
  downloadUrl: string
  versioned?: boolean
  onLink?: LinkHandler
}

export function StoredFilePreview({ name, size, src, downloadUrl, versioned, onLink }: StoredFilePreviewProps) {
  const t = useT()
  const f = useFormat()
  const label = t('knowledge.preview.label', { name })
  const props = { src, size, label }
  const key = JSON.stringify([src, name, size])
  const lastDot = name.lastIndexOf('.')
  const extension = lastDot > 0 ? name.slice(lastDot + 1) : ''
  const html = /^html?$/i.test(extension) && onLink ? onLink : undefined
  const kind = extension.toLowerCase() === 'pdf' ? 'pdf' : isSvg(name) ? 'svg' : 'text'
  return (
    <section className="kb-file" aria-label={label}>
      {isImage(name) || isAudio(name) || isVideo(name) ? (
        <NativePreview key={key} {...props} name={name} />
      ) : isWord(name) || isSlides(name) || isSpreadsheet(name) ? (
        <FilePreview key={key} src={src} size={size} name={name} />
      ) : kind !== 'text' || html || TEXT_FILE.test(name) ? (
        <BufferedPreview key={key} {...props} kind={kind} html={html} />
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
        <ButtonLink plain href={downloadUrl} download icon="download">
          {t('knowledge.doc.download')}
        </ButtonLink>
        <Details className="kb-preview-note" items={[extension.toUpperCase(), f.bytes(size)]} />
      </div>
      {versioned === false && <p className="kb-preview-note">{t('knowledge.notVersioned')}</p>}
    </section>
  )
}

type PreviewSource = { src: string; size: number; label: string }

function NativePreview({ src, size, label, name }: PreviewSource & { name: string }) {
  const [failed, setFailed] = useState(false)
  const [picture, setPicture] = useState<{ file: Blob; animated: boolean } | null>(null)
  const [ended, setEnded] = useState(false)
  const reduced = useMediaQuery(REDUCED_MOTION)
  const [login] = useState(() => {
    const current = browserLogin()
    return current && current.user === sessionUser() ? current : null
  })
  const image = isImage(name)
  useEffect(() => {
    const controller = new AbortController()
    const same = sameSession()
    const unsubscribe = onSessionChange(() => {
      controller.abort()
      setEnded(true)
    })
    if (image && size <= MAX_PREVIEW_BYTES) {
      readPreviewBytes(src, controller.signal, MAX_PREVIEW_BYTES).then(
        (bytes) => {
          if (controller.signal.aborted || !same()) return
          const checked = bytes && readPicture(bytes)
          if (bytes && checked)
            setPicture({ file: new Blob([bytes], { type: checked.type }), animated: checked.animated })
          else setFailed(true)
        },
        () => {
          if (!controller.signal.aborted && same()) setFailed(true)
        },
      )
    }
    return () => {
      unsubscribe()
      controller.abort()
    }
  }, [src, size, image])
  if (failed || ended) return <PreviewFailed />
  if (image) {
    if (size > MAX_PREVIEW_BYTES) return <PreviewTooLarge limit={MAX_PREVIEW_BYTES} />
    if (!picture) return <PictureBox />
    const still = picture.animated && reduced
    return <CheckedPicture key={String(still)} file={picture.file} still={still} label={label} />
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

function CheckedPicture({ file, still, label }: { file: Blob; still: boolean; label: string }) {
  const t = useT()
  const [address, setAddress] = useState<string | null>(null)
  const [loaded, setLoaded] = useState(false)
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    let open = true
    let url: string | null = null
    const show = (shown: Blob | null) => {
      if (!open) return
      if (!shown) {
        setFailed(true)
        return
      }
      url = URL.createObjectURL(shown)
      setAddress(url)
    }
    if (still) firstFrame(file).then(show, () => show(null))
    else show(file)
    return () => {
      open = false
      if (url) URL.revokeObjectURL(url)
    }
  }, [file, still])
  if (failed) return <PreviewFailed />
  return (
    <>
      <PictureBox loaded={loaded}>
        {address && (
          <img
            className="kb-preview-image"
            alt={label}
            hidden={!loaded}
            onLoad={() => setLoaded(true)}
            onError={() => setFailed(true)}
            src={address}
          />
        )}
      </PictureBox>
      {still && loaded && <p className="kb-preview-note">{t('knowledge.preview.still')}</p>}
    </>
  )
}

function PictureBox({ loaded = false, children }: { loaded?: boolean; children?: ReactNode }) {
  return (
    <div className="kb-preview-image-box" aria-busy={!loaded}>
      {!loaded && <PreviewLoading />}
      {children}
    </div>
  )
}

type BufferedKind = keyof typeof BUFFERED_LIMITS

function BufferedPreview({ src, size, label, kind, html }: PreviewSource & { kind: BufferedKind; html?: LinkHandler }) {
  const [result, setResult] = useState<ArrayBuffer | 'loading' | 'failed' | null>('loading')
  const limit = BUFFERED_LIMITS[kind]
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
  if (kind === 'svg')
    return <SvgPicture source={result} label={label} loading={<PreviewLoading />} failed={<PreviewFailed />} />
  if (kind === 'pdf')
    return <PdfPreview bytes={result} label={label} loading={<PreviewLoading />} failed={<PreviewFailed />} />
  return <TextPreview bytes={result} html={html} label={label} onFailed={() => setResult('failed')} />
}

function TextPreview({
  bytes,
  label,
  html,
  onFailed,
}: {
  bytes: ArrayBuffer
  label: string
  html?: LinkHandler
  onFailed: () => void
}) {
  const t = useT()
  let value: string
  try {
    value = new TextDecoder('utf-8', { fatal: true }).decode(bytes)
  } catch {
    return <PreviewFailed />
  }
  if (value.includes('\0')) return <PreviewFailed />
  if (!value.trim()) return <p className="kb-preview-note">{t('knowledge.preview.empty')}</p>
  if (html) return <HtmlPreview text={value} label={label} onLink={html} onFailed={onFailed} />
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
