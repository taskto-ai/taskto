import { useT } from '../i18n'
import { Disclosure } from './Disclosure'
import { Specimen } from './GalleryParts'
import { Icon } from './Icon'

export const title = 'Disclosure'

export default function DisclosureGallery() {
  const t = useT()
  return (
    <>
      <Specimen caption={t('gallery.disclosure.line')}>
        <div style={{ inlineSize: '100%' }}>
          <Disclosure
            icon={<Icon name="file" size={16} />}
            summary={t('gallery.layout.equipment')}
            end={t('gallery.layout.done')}
          >
            {t('gallery.layout.equipmentDetail')}
          </Disclosure>
          <Disclosure icon={<Icon name="boards" size={16} />} summary={t('gallery.layout.cardTitle')} opensByItself>
            {t('gallery.layout.cardBody')}
          </Disclosure>
        </div>
      </Specimen>
      <Specimen caption={t('gallery.disclosure.text')}>
        <Disclosure look="text" summary={t('gallery.disclosure.more')}>
          {t('gallery.layout.cardBody')}
        </Disclosure>
      </Specimen>
    </>
  )
}
