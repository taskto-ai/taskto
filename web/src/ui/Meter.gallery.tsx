import { useT } from '../i18n'
import { Specimen, SpecimenGrid } from './GalleryParts'
import { Meter } from './Meter'

export const title = 'Meter'

export default function MeterGallery() {
  const t = useT()
  return (
    <SpecimenGrid>
      <Specimen caption={t('gallery.meter.normal')}>
        <Meter value={50} max={100} label={t('gallery.meter.label', { percent: 50 })} />
      </Specimen>
      <Specimen caption={t('gallery.meter.warning')}>
        <Meter value={92} max={100} label={t('gallery.meter.label', { percent: 92 })} />
      </Specimen>
      <Specimen caption={t('gallery.meter.danger')}>
        <Meter value={100} max={100} label={t('gallery.meter.label', { percent: 100 })} />
      </Specimen>
      <Specimen caption={t('gallery.meter.steady')}>
        <Meter steady value={100} max={100} label={t('gallery.meter.label', { percent: 100 })} />
      </Specimen>
    </SpecimenGrid>
  )
}
