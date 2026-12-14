import { useT } from '../i18n'
import { Details } from './Details'
import { Specimen } from './GalleryParts'

export const title = 'Details'

export default function DetailsGallery() {
  const t = useT()
  return (
    <Specimen caption={t('gallery.detailsCaption')}>
      <Details
        items={[
          t('gallery.state.default'),
          t('gallery.state.checked'),
          t('gallery.state.disabled'),
          t('gallery.state.error'),
        ]}
      />
    </Specimen>
  )
}
