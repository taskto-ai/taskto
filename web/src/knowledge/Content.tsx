import type { Doc } from '../api'
import { useT } from '../i18n'
import { type LinkHandler, Markdown } from '../markdown'
import { StoredFilePreview } from './preview/StoredFilePreview'
import './prose.css'

export function Content({ url, doc, onLink }: { url: string; doc: Doc; onLink: LinkHandler }) {
  const t = useT()
  if (doc.content !== undefined) {
    return doc.content.trim() ? (
      <Markdown text={doc.content} onLink={onLink} look="document" headingShift={1} headingFloor={2} />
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
