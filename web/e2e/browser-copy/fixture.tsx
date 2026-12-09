import '@fontsource-variable/inter/wght.css'
import '../../src/ui/index.css'
import '../../src/styles.css'
import { createRoot } from 'react-dom/client'
import type { BrowserStatus } from '../../src/api'
import { BrowserPanel } from '../../src/browser/BrowserPanel'
import { ComputersContext } from '../../src/browser/computers'

const params = new URLSearchParams(location.search)
const computer = params.has('computer')
const routed = params.has('routed')
window.fetch = async () =>
  new Response(
    JSON.stringify({
      nodes: [{ id: 2, name: 'Studio Mac', confirmed: true, online: true, workspaces: [1] }],
      workspaces_off: [],
    }),
    { headers: { 'Content-Type': 'application/json' } },
  )
const status: BrowserStatus = {
  enabled: true,
  browsers: {
    personal: { available: true, running: computer, live: false },
    testing: { available: true, running: false, live: false },
  },
  location: computer
    ? { kind: 'computer', node_id: 2, name: 'Studio Mac', online: true }
    : { kind: 'server', online: false },
  route: routed
    ? { state: 'routed', node_id: 2, name: 'Studio Mac', available: true }
    : { state: 'direct', available: true },
}
createRoot(document.getElementById('root')!).render(
  <main
    style={{
      inlineSize: 'min(100%, 31.25rem)',
      marginBlock: 'var(--space-8)',
      marginInline: 'auto',
      paddingInline: 'var(--space-4)',
      boxSizing: 'border-box',
    }}
  >
    <ComputersContext value={true}>
      <BrowserPanel
        status={{ data: status, error: null, reload: () => {}, loading: false }}
        interactive={false}
        onInteractive={() => {}}
        onClose={() => {}}
        workspace={1}
      />
    </ComputersContext>
  </main>,
)
