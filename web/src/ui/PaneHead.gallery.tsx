import { useT } from '../i18n'
import { Button } from './Button'
import { Specimen } from './GalleryParts'
import { IconButton } from './IconButton'
import { MenuItem } from './Menu'
import { PaneHead, PaneLink, PaneMore } from './PaneHead'
import { Row, Rows } from './Rows'

export const title = 'PaneHead'

export default function PaneHeadGallery() {
  const t = useT()
  return (
    <Specimen caption={t('gallery.layout.rows')}>
      <div style={{ inlineSize: 'var(--width-menu-max)' }}>
        <PaneHead
          level={2}
          title={t('gallery.layout.appsTitle')}
          actions={
            <>
              <IconButton size="sm" icon="search" label={t('shell.sections.apps')} />
              <Button size="sm">{t('gallery.layout.openApp')}</Button>
              <PaneMore label={t('ui.moreActions')}>
                <MenuItem icon="copy" onSelect={() => {}}>
                  {t('gallery.layout.duplicate')}
                </MenuItem>
              </PaneMore>
            </>
          }
        >
          <PaneLink icon="clock" href="#history">
            {t('gallery.layout.history')}
          </PaneLink>
        </PaneHead>
        <Rows label={t('gallery.layout.appsTitle')} pane>
          <Row title={t('gallery.layout.currentRow')} detail={t('gallery.layout.currentDetail')} href="#one" current />
          <Row title={t('gallery.layout.equipment')} detail={t('gallery.layout.equipmentDetail')} href="#two" />
        </Rows>
      </div>
    </Specimen>
  )
}
