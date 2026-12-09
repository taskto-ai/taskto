import '@fontsource-variable/inter/wght.css'
import '../../src/ui/index.css'
import '../../src/styles.css'
import { createRoot } from 'react-dom/client'
import type { BrowserStatus } from '../../src/api'
import { BrowserPanel } from '../../src/browser/BrowserPanel'
import { ComputersContext } from '../../src/browser/computers'

const computer = new URLSearchParams(location.search).has('computer')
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
  route: { state: 'direct', available: true },
}
createRoot(document.getElementById('root')!).render(
  <main style={{ width: 500, margin: '32px auto' }}>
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
