import type { ServerDiagnostics } from '../api.gen'
import { SECTIONS, type Section } from '../router'

function versionLabel(value: string | null) {
  if (value && value.length <= 100 && /^(?:dev|v(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)\.(?:0|[1-9]\d*))$/.test(value))
    return value
  if (value && /^[0-9a-f]{40}$/.test(value)) return value.slice(0, 8)
  return 'unknown'
}

function browserFamily(ua: string) {
  if (/Edg(A|iOS)?\//.test(ua)) return 'edge'
  if (/Firefox\/|FxiOS\//.test(ua)) return 'firefox'
  if (/Chrome\/|CriOS\//.test(ua)) return 'chromium'
  if (/Safari\//.test(ua)) return 'safari'
  return 'other'
}

export async function diagnosticZip(section: Section, version: string | null, server?: ServerDiagnostics) {
  const report = {
    format: 1,
    created: new Date().toISOString(),
    section: SECTIONS.includes(section) ? section : 'unknown',
    version: versionLabel(version),
    browser: {
      family: browserFamily(navigator.userAgent),
      online: navigator.onLine === true,
      secureContext: window.isSecureContext === true,
      serviceWorker: !!navigator.serviceWorker?.controller,
      viewport: window.innerWidth < 600 ? 'small' : window.innerWidth < 1024 ? 'medium' : 'large',
    },
    server: server && {
      database_reachable: server.database_reachable === true,
      agent: ['starting', 'ready', 'stopped', 'off'].includes(server.agent) ? server.agent : 'unknown',
      backup: ['none', 'pending', 'ok', 'incomplete', 'failing', 'late'].includes(server.backup)
        ? server.backup
        : 'unknown',
    },
  }
  const { default: JSZip } = await import('jszip')
  return new JSZip().file('diagnostics.json', JSON.stringify(report, null, 2)).generateAsync({ type: 'arraybuffer' })
}
