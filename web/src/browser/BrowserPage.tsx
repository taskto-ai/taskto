import { useState } from 'react'
import { api, BROWSER, type BrowserStatus } from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { routePath, useNavigate, usePlaceClose, usePlaceTitle } from '../router'
import { Page } from '../ui/Page'
import { BrowserPanel } from './BrowserPanel'

export function BrowserPage({ workspace }: { workspace: number }) {
  const status = useLoad(() => api<BrowserStatus>(BROWSER), [])
  const [interactive, setInteractive] = useState(false)
  const t = useT()
  const navigate = useNavigate()
  const closeTab = usePlaceClose()
  usePlaceTitle(t('browser.yours'))
  return (
    <Page>
      <BrowserPanel
        workspace={workspace}
        status={status}
        interactive={interactive}
        onInteractive={setInteractive}
        onClose={() => (closeTab ? closeTab() : navigate(routePath({ workspace, section: 'home' })))}
      />
    </Page>
  )
}
