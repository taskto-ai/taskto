import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { initLocale } from '../i18n'
import { Notice } from '../ui/Notice'
import { Page } from '../ui/Page'
import { PageHeader } from '../ui/PageHeader'
import type { Bridge } from './bridge'
import { usePanelT } from './i18n'
import { PanelApp } from './PanelApp'

function NoBridge() {
  const t = usePanelT()
  return (
    <Page layout="form">
      <PageHeader title={t('panel.title')} />
      <Notice tone="danger" title={t('panel.unreachable.title')}>
        {t('panel.unreachable.never')}
      </Notice>
    </Page>
  )
}

export async function start(root: HTMLElement, load: () => Promise<Bridge>) {
  const [bridge] = await Promise.all([load().catch(() => null), initLocale()])
  const page = createRoot(root)
  page.render(<StrictMode>{bridge ? <PanelApp bridge={bridge} /> : <NoBridge />}</StrictMode>)
  return page
}
