import { api, type PublicationList } from '../api'
import type { DocumentPinList } from '../api.gen'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { sessionUser, steps } from '../session'
import { Notice } from '../ui/Notice'

export type DocumentImpactState = {
  checking: boolean
  failed: boolean
  publicationTitle?: string
  pinned: boolean
}

export function useDocumentImpact(base: string | undefined, path: string): DocumentImpactState {
  const user = sessionUser()
  const publications = useLoad(() => {
    if (!base) return Promise.resolve(null)
    const s = steps()
    return api<PublicationList>(`${base}/publications`).then(s.check)
  }, [base, user])
  const pins = useLoad(() => {
    if (!base) return Promise.resolve(null)
    const s = steps()
    return api<DocumentPinList>(`${base}/document-pins`).then(s.check)
  }, [base, user])
  const publication = publications.data?.publications.find(
    (p) => p.kind === 'document' && p.subject === path && !p.ended && user !== null && p.created_by === user,
  )
  return {
    checking: !!base && (!!publications.loading || !!pins.loading),
    failed: !!publications.error || !!pins.error,
    publicationTitle: publication?.title,
    pinned: !!pins.data?.docs.some((doc) => doc.path === path),
  }
}

export function DocumentImpact({ path, impact }: { path: string; impact: DocumentImpactState }) {
  const t = useT()
  return (
    <Notice tone="warning" live={false}>
      <p>{t('knowledge.impact.general')}</p>
      {impact.checking && <p role="status">{t('knowledge.impact.checking')}</p>}
      {!impact.checking && impact.failed && <p>{t('knowledge.impact.failed')}</p>}
      {impact.publicationTitle !== undefined && (
        <p>{t('knowledge.impact.publication', { title: impact.publicationTitle })}</p>
      )}
      {impact.pinned && <p>{t('knowledge.impact.pin', { path })}</p>}
    </Notice>
  )
}
