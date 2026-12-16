const MAX_PATH_BYTES = 512
export const PAGES = [
  'home',
  'conversations',
  'knowledge',
  'boards',
  'apps',
  'files',
  'notifications',
  'settings',
  'admin',
  'server',
]
const PREFIX = /^\/w\/(0|[1-9]\d*)\//

const NON_ASCII_BYTE = '\ufffd'

function decodeSegment(segment: string): string | null {
  if (segment === '' || /[/\\?#]/.test(segment) || /%(?![0-9a-fA-F]{2})/.test(segment)) return null
  const decoded = segment.replace(/%([0-9a-fA-F]{2})/g, (_, hex: string) => {
    const byte = Number.parseInt(hex, 16)
    return byte < 0x80 ? String.fromCharCode(byte) : NON_ASCII_BYTE
  })
  if (decoded.includes('\\')) return null
  for (let i = 0; i < decoded.length; i++) {
    const code = decoded.charCodeAt(i)
    if (code < 0x20 || code === 0x7f) return null
  }
  return decoded
}

function validSegment(segment: string): boolean {
  const decoded = decodeSegment(segment)
  return decoded !== null && !decoded.includes('/') && decoded !== '.' && decoded !== '..'
}

function validDocumentSegment(segment: string): boolean {
  const decoded = decodeSegment(segment)
  if (decoded === null) return false
  const at = decoded.indexOf(':')
  const space = at < 0 ? '' : decoded.slice(0, at)
  if (at < 0 || !/^\d+$/.test(space)) return !decoded.includes('/') && decoded !== '.' && decoded !== '..'
  const path = decoded.slice(at + 1)
  return path === '' || path.split('/').every((element) => element !== '' && element !== '.' && element !== '..')
}

export function isRoutePath(path: string, workspace?: number): boolean {
  if (new TextEncoder().encode(path).length > MAX_PATH_BYTES) return false
  const prefix = PREFIX.exec(path)
  if (!prefix || (workspace !== undefined && !path.startsWith(`/w/${workspace}/`))) return false
  const rest = path.slice(prefix[0].length)
  return PAGES.some((page) => {
    if (rest === page) return true
    if (!rest.startsWith(`${page}/`)) return false
    const segment = rest.slice(page.length + 1)
    if (page === 'knowledge' && decodeSegment(segment)?.startsWith('folder:')) {
      const rest = decodeSegment(segment)?.slice(7) ?? ''
      return /^\d+:.+/.test(rest) && validDocumentSegment(encodeURIComponent(rest))
    }
    const folder = page === 'files' ? /^folder(?:%3a|:)/i.exec(segment) : null
    if (folder) return validDocumentSegment(`0%3A${segment.slice(folder[0].length)}`)
    return page === 'files' || page === 'knowledge' ? validDocumentSegment(segment) : validSegment(segment)
  })
}
