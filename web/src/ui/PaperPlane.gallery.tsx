import { useT } from '../i18n'
import { Specimen } from './GalleryParts'
import { PaperPlane } from './PaperPlane'
import { ShimmerText } from './ShimmerText'

export const title = 'PaperPlane'

export default function PaperPlaneGallery() {
  const t = useT()
  return (
    <Specimen caption={t('gallery.state.loading')}>
      <PaperPlane />
      <ShimmerText>{t('conversations.agentWorkingLive')}</ShimmerText>
    </Specimen>
  )
}
