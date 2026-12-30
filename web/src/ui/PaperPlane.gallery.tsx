import { useT } from '../i18n'
import { Specimen } from './GalleryParts'
import { PaperPlane } from './PaperPlane'
import { ShimmerText } from './ShimmerText'
import { Spinner } from './Spinner'

export const title = 'PaperPlane'

export default function PaperPlaneGallery() {
  const t = useT()
  return (
    <>
      <Specimen caption={t('gallery.state.loading')}>
        <PaperPlane />
        <ShimmerText>{t('conversations.agentWorkingLive')}</ShimmerText>
        <Spinner />
        <Spinner size="sm" />
      </Specimen>
      <Specimen caption={t('gallery.layout.empties')}>
        <PaperPlane landing />
      </Specimen>
    </>
  )
}
