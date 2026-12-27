export const DESKTOP_APPROVE_PATH = '/desktop/sign-in'
export const DESKTOP_EXCHANGE_PATH = '/desktop/exchange'
export const DESKTOP_DONE_PATH = '/desktop/done'

export type DesktopRequest = { challenge: string; state: string; port: number }
export type DesktopProof = { code: string; verifier: string }

const TOKEN = /^[A-Za-z0-9_-]{43}$/
const VERIFIER = /^[A-Za-z0-9._~-]{43,128}$/
const PORT = /^[1-9][0-9]{3,4}$/

function exactly<K extends string>(hash: string, names: readonly K[]): Record<K, string> | null {
  const given = new URLSearchParams(hash.replace(/^#/, ''))
  const keys = [...given.keys()]
  if (keys.length !== names.length || !names.every((n) => given.has(n))) return null
  return Object.fromEntries(names.map((n) => [n, given.get(n) ?? ''])) as Record<K, string>
}

export function desktopRequestOf(hash: string): DesktopRequest | null {
  const f = exactly(hash, ['challenge', 'state', 'port'])
  if (!f || !TOKEN.test(f.challenge) || !TOKEN.test(f.state) || !PORT.test(f.port)) return null
  const port = Number(f.port)
  return port >= 1024 && port <= 65535 ? { challenge: f.challenge, state: f.state, port } : null
}

export function takeDesktopProof(): DesktopProof | null {
  const f = exactly(window.location.hash, ['code', 'verifier'])
  if (window.location.hash) window.history.replaceState(null, '', window.location.pathname)
  return f && TOKEN.test(f.code) && VERIFIER.test(f.verifier) ? f : null
}

export function returnsToTheApp(redirect: string, { port, state }: DesktopRequest): boolean {
  const base = `http://127.0.0.1:${port}/signin?`
  return redirect.startsWith(base) && new URLSearchParams(redirect.slice(base.length)).get('state') === state
}
