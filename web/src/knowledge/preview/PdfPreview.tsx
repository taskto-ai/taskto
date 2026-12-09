import type { PDFDocumentLoadingTask, PDFDocumentProxy, RenderTask } from 'pdfjs-dist'
import workerUrl from 'pdfjs-dist/build/pdf.worker.min.mjs?url'
import { type ReactNode, useEffect, useRef, useState } from 'react'
import { useFormat, useT } from '../../i18n'
import { sameSession } from '../../session'
import { Button } from '../../ui/Button'

const MAX_PAGE_EDGE = 2048
const MAX_IMAGE_PIXELS = 16_000_000

export function PdfPreview({
  bytes,
  label,
  loading,
  failed,
}: {
  bytes: ArrayBuffer
  label: string
  loading: ReactNode
  failed: ReactNode
}) {
  const [pdf, setPdf] = useState<PDFDocumentProxy | 'failed' | null>(null)
  useEffect(() => {
    let active = true
    let task: PDFDocumentLoadingTask | undefined
    const same = sameSession()
    import('pdfjs-dist')
      .then(async ({ getDocument, GlobalWorkerOptions }) => {
        if (!active || !same()) return
        GlobalWorkerOptions.workerSrc = workerUrl
        task = getDocument({
          data: bytes.slice(0),
          maxImageSize: MAX_IMAGE_PIXELS,
          useWasm: false,
          useSystemFonts: true,
          enableXfa: false,
        })
        const doc = await task.promise
        if (active && same()) setPdf(doc)
      })
      .catch(() => {
        if (active && same()) setPdf('failed')
      })
    return () => {
      active = false
      void task?.destroy().catch(() => {})
    }
  }, [bytes])
  if (pdf === 'failed') return failed
  if (!pdf) return loading
  return <PdfPage pdf={pdf} label={label} loading={loading} failed={failed} />
}

function PdfPage({
  pdf,
  label,
  loading,
  failed,
}: {
  pdf: PDFDocumentProxy
  label: string
  loading: ReactNode
  failed: ReactNode
}) {
  const t = useT()
  const f = useFormat()
  const canvas = useRef<HTMLCanvasElement>(null)
  const [page, setPage] = useState(1)
  const [rendered, setRendered] = useState<{ page: number; ok: boolean } | null>(null)
  useEffect(() => {
    const target = canvas.current
    if (!target) return
    const same = sameSession()
    let active = true
    let task: RenderTask | undefined
    pdf
      .getPage(page)
      .then(async (source) => {
        if (!active || !same()) return
        const original = source.getViewport({ scale: 1 })
        const viewport = source.getViewport({
          scale: Math.min(2, MAX_PAGE_EDGE / Math.max(original.width, original.height)),
        })
        target.width = Math.ceil(viewport.width)
        target.height = Math.ceil(viewport.height)
        task = source.render({ canvas: target, viewport })
        await task.promise
        source.cleanup()
        if (active && same()) setRendered({ page, ok: true })
      })
      .catch(() => {
        if (active && same()) setRendered({ page, ok: false })
      })
    return () => {
      active = false
      task?.cancel()
    }
  }, [pdf, page])

  const ready = rendered?.page === page
  const pageLabel = t('knowledge.preview.pageOf', { page: f.number(page), total: f.number(pdf.numPages) })
  const jump = (to: number) => {
    setRendered(null)
    setPage(to)
  }
  return (
    <div className="kb-preview-pdf">
      {pdf.numPages > 1 && (
        <div className="kb-preview-pages">
          <Button size="sm" onClick={() => jump(page - 1)} disabled={page === 1}>
            {t('knowledge.preview.previousPage')}
          </Button>
          <span role="status">{pageLabel}</span>
          <Button size="sm" onClick={() => jump(page + 1)} disabled={page === pdf.numPages}>
            {t('knowledge.preview.nextPage')}
          </Button>
        </div>
      )}
      {!ready && loading}
      {ready && !rendered.ok && failed}
      <canvas
        ref={canvas}
        className="kb-preview-pdf-page"
        hidden={!ready || !rendered.ok}
        role="img"
        aria-label={label}
      />
    </div>
  )
}
