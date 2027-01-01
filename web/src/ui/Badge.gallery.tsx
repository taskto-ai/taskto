import { useT } from '../i18n'
import { Badge } from './Badge'
import { Specimen } from './GalleryParts'

export const title = 'Badge'

export default function BadgeGallery() {
  const t = useT()
  return (
    <Specimen caption={t('gallery.state.tones')}>
      <Badge tone="success">{t('gallery.sample.live')}</Badge>
      <Badge icon="edit">{t('gallery.sample.draft')}</Badge>
      <Badge tone="info">{t('gallery.sample.syncing')}</Badge>
      <Badge tone="warning">{t('gallery.sample.needsReview')}</Badge>
      <Badge tone="danger">{t('gallery.sample.overdueBadge')}</Badge>
      <Badge icon="offline">{t('gallery.sample.offline')}</Badge>
    </Specimen>
  )
}
