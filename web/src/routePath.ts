const MAX_PATH_BYTES = 512
const PAGES = ['home', 'conversations', 'knowledge', 'boards', 'apps', 'notifications', 'settings']
const PREFIX = /^\/w\/(0|[1-9]\d*)\//

function decodeSegment(segment: string): string | null {
  if (segment === '' || /[/\\?#]/.test(segment)) return null
  let decoded = ''
  for (let i = 0; i < segment.length; i++) {
    const c = segment[i]
    if (c !== '%') {
      decoded += c
      continue
    }
    const hex = segment.slice(i + 1, i + 3)
    if (!/^[0-9A-Fa-f]{2}$/.test(hex)) return null
    decoded += String.fromCharCode(Number.parseInt(hex, 16))
    i += 2
  }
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
    return page === 'knowledge' ? validDocumentSegment(segment) : validSegment(segment)
  })
}
