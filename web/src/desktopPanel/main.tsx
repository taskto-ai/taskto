import '../ui/index.css'
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { initLocale } from '../i18n'
import '@fontsource-variable/bricolage-grotesque/wght.css'
import '@fontsource-variable/inter/wght.css'
import '@fontsource-variable/jetbrains-mono/wght.css'
import '../styles.css'
import { appBridge } from './bridge'
import { PanelApp } from './PanelApp'

const root = document.getElementById('root')
if (!root) throw new Error('index.html has no #root element')

const [bridge] = await Promise.all([appBridge(), initLocale()])

createRoot(root).render(
  <StrictMode>
    <PanelApp bridge={bridge} />
  </StrictMode>,
)
