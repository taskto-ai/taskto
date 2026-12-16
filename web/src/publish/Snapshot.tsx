import { useMemo } from 'react'
import type { PublicPage } from '../api'
import { useT } from '../i18n'
import { PdfPreview } from '../knowledge/preview/PdfPreview'
import site from './site.js?raw'

const policy =
  "default-src 'none'; script-src 'unsafe-inline' blob:; style-src 'unsafe-inline' blob:; img-src blob: data:; font-src blob:; base-uri 'none'; form-action 'none'"

export function Snapshot({ page }: { page: PublicPage }) {
  const t = useT()
  const first = page.files?.[0]
  const frame = useMemo(() => {
    if (first?.type !== 'text/html') return ''
    const data = JSON.stringify(page.files).replaceAll('<', '\\u003c')
    const html = `<!doctype html><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="${policy}"><meta name="referrer" content="no-referrer"><body><script type="application/json" id="files">${data}</script><script type="module">${site}</script>`
    return `data:text/html;charset=utf-8,${encodeURIComponent(html)}`
  }, [first, page.files])
  const pdf = useMemo(
    () => (first?.type === 'application/pdf' ? Uint8Array.from(atob(first.data), (c) => c.charCodeAt(0)).buffer : null),
    [first],
  )
  if (!first) return null
  if (frame)
    return (
      <iframe
        className="pub-site"
        title={page.title}
        sandbox="allow-scripts"
        referrerPolicy="no-referrer"
        src={frame}
      />
    )
  const url = `data:${first.type};base64,${first.data}`
  if (pdf)
    return (
      <>
        <PdfPreview
          bytes={pdf}
          label={page.title}
          loading={t('publish.public.loading')}
          failed={t('publish.public.failed')}
        />
        <a download={first.name} href={url}>
          {t('publish.pdf')}
        </a>
      </>
    )
  return <img className="pub-image" src={url} alt={page.title} />
}
