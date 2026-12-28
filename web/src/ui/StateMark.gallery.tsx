import { useT } from '../i18n'
import { Specimen } from './GalleryParts'
import { StateMark } from './StateMark'

export const title = 'StateMark'

export default function StateMarkGallery() {
  const t = useT()
  return (
    <Specimen caption={t('gallery.state.default')}>
      <StateMark icon="lock" label={t('gallery.sample.markHost')} />
      <StateMark icon="restart" label={t('gallery.sample.markRestart')} />
    </Specimen>
  )
}
