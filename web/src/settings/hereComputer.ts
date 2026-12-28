import type { ComputerNode } from '../api'
import { draftKey, readJson, writeState } from '../uiState'
import { inDesktopApp } from './desktopApp'

type Here = { id: number } | { known: number[]; until: number }

const LATE_MS = 60_000

const key = () => (inDesktopApp() ? draftKey('here') : null)

const systemHere = (): string | null => {
  const agent = navigator.userAgent
  if (/Windows/.test(agent)) return 'windows'
  if (/Macintosh|Mac OS X/.test(agent)) return 'darwin'
  return /Linux|X11/.test(agent) ? 'linux' : null
}

export function expectHere(known: Pick<ComputerNode, 'id'>[], until: number): void {
  const at = key()
  if (at) writeState(at, JSON.stringify({ known: known.map((n) => n.id), until } satisfies Here))
}

export function settleHere(nodes: Pick<ComputerNode, 'id' | 'os'>[]): void {
  const at = key()
  const saved = at && readJson<Here>(at)
  if (!at || !saved || !('known' in saved)) return
  const added = nodes.filter((n) => !saved.known.includes(n.id))
  if (added.length === 0 && Date.now() < saved.until + LATE_MS) return
  const [only] = added
  const system = systemHere()
  const sure = added.length === 1 && only && (system === null || only.os === system)
  writeState(at, sure ? JSON.stringify({ id: only.id } satisfies Here) : null)
}

export function hereComputer(): number | null {
  const at = key()
  const saved = at && readJson<Here>(at)
  return saved && 'id' in saved && typeof saved.id === 'number' ? saved.id : null
}
