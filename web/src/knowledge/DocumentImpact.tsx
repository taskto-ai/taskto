import { api, type PublicationList } from '../api'
import type { DocumentPinList } from '../api.gen'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { sessionUser, steps } from '../session'
import { Notice } from '../ui/Notice'

export function DocumentImpact({ base, path }: { base: string; path: string }) {
  const t = useT()
  const user = sessionUser()
  const publications = useLoad(() => {
    const s = steps()
    return api<PublicationList>(`${base}/publications`).then(s.check)
  }, [base, user])
  const pins = useLoad(() => {
    const s = steps()
    return api<DocumentPinList>(`${base}/document-pins`).then(s.check)
  }, [base, user])
  const publication = publications.data?.publications.find(
    (p) => p.kind === 'document' && p.subject === path && user !== null && p.created_by === user,
  )
  const pinned = pins.data?.docs.some((doc) => doc.path === path)
  return (
    <Notice tone="warning" live={false}>
      <p>{t('knowledge.impact.general')}</p>
      {publication && <p>{t('knowledge.impact.publication', { title: publication.title })}</p>}
      {pinned && <p>{t('knowledge.impact.pin', { path })}</p>}
    </Notice>
  )
}
