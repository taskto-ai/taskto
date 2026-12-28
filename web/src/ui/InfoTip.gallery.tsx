import { useT } from '../i18n'
import { Button } from './Button'
import { Specimen } from './GalleryParts'
import { InfoTip } from './InfoTip'

export const title = 'InfoTip'

export default function InfoTipGallery() {
  const t = useT()
  return (
    <>
      <Specimen caption={t('gallery.state.default')}>
        <InfoTip size="md" label={t('gallery.sample.infoTip')}>
          <p>{t('gallery.sample.infoTipText')}</p>
        </InfoTip>
      </Specimen>
      <Specimen caption={t('gallery.state.small')}>
        <InfoTip label={t('gallery.sample.infoTip')}>
          <p>{t('gallery.sample.infoTipText')}</p>
        </InfoTip>
      </Specimen>
      <Specimen caption={t('gallery.sample.infoTipLong')}>
        <InfoTip label={t('gallery.sample.infoTip')}>
          <p>{t('gallery.sample.infoTipText')}</p>
          <div>
            <Button size="sm" icon="copy">
              {t('gallery.sample.tooltipButton')}
            </Button>
          </div>
        </InfoTip>
      </Specimen>
    </>
  )
}
