import type { Doc } from '../api'
import { useT } from '../i18n'
import { type LinkHandler, Markdown, MarkdownImageUrl } from '../markdown'
import { localImageSrc } from './docs'
import { StoredFilePreview } from './preview/StoredFilePreview'
import './prose.css'

export function Content({ url, doc, onLink }: { url: string; doc: Doc; onLink: LinkHandler }) {
  const t = useT()
  if (doc.content !== undefined) {
    const base = url.includes('/docs/') ? url.slice(0, url.indexOf('/docs/')) : ''
    const resolveImage = (href: string) => (base === '' ? null : localImageSrc(base, doc.path, href))
    return doc.content.trim() ? (
      <MarkdownImageUrl.Provider value={resolveImage}>
        <Markdown text={doc.content} onLink={onLink} look="document" headingShift={1} headingFloor={2} />
      </MarkdownImageUrl.Provider>
    ) : (
      <p className="kb-note">{t('knowledge.doc.empty')}</p>
    )
  }
  const raw = `${url}${url.includes('?') ? '&' : '?'}raw=true`
  return (
    <StoredFilePreview
      name={doc.path.split('/').pop() ?? doc.path}
      size={doc.size}
      versioned={doc.versioned}
      src={`${raw}&version=${encodeURIComponent(doc.version)}`}
      downloadUrl={raw}
      onLink={onLink}
    />
  )
}
