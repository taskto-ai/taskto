import { useT } from '../i18n'
import { Specimen } from './GalleryParts'
import { Page } from './Page'
import { PageHeader } from './PageHeader'

export const title = 'Page'

const LAYOUTS = ['form', 'collection', 'workspace'] as const

export default function PageGallery() {
  const t = useT()
  return (
    <Specimen caption={t('gallery.layout.widths')}>
      <div style={{ display: 'grid', gap: 'var(--space-4)', inlineSize: '100%' }}>
        {LAYOUTS.map((layout) => (
          <div key={layout} style={{ blockSize: '160px', border: '1px solid var(--color-border-strong)' }}>
            <Page layout={layout}>
              <PageHeader level={2} title={layout} help={t('gallery.layout.widthHelp')} />
              <div style={{ blockSize: '240px', background: 'var(--color-bg-sunken)' }} />
            </Page>
          </div>
        ))}
      </div>
    </Specimen>
  )
}
