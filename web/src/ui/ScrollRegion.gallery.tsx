import { useT } from '../i18n'
import { Specimen } from './GalleryParts'
import { ScrollRegion } from './ScrollRegion'

export const title = 'ScrollRegion'

export default function ScrollRegionGallery() {
  const t = useT()
  return (
    <Specimen caption={t('gallery.layout.scrollRegions')}>
      <div style={{ inlineSize: '320px', maxInlineSize: '100%' }}>
        <ScrollRegion label={t('gallery.layout.scrollLabel')}>
          <div style={{ inlineSize: 'max-content', font: 'var(--type-ui)' }}>
            {`${t('gallery.layout.scrollRegions')} `.repeat(3)}
          </div>
        </ScrollRegion>
      </div>
    </Specimen>
  )
}
