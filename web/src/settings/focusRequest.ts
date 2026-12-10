const LIFETIME_MS = 30_000

let pending: { workspace: number; name: string; at: number } | null = null
const listeners = new Set<() => void>()

export function requestSettingFocus(workspace: number, name: string) {
  pending = { workspace, name, at: Date.now() }
  for (const listener of [...listeners]) listener()
}

export function onSettingFocusRequest(listener: () => void): () => void {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

export function takeSettingFocus(workspace: number, name: string): boolean {
  const asked = pending
  if (!asked || asked.workspace !== workspace || asked.name !== name) return false
  pending = null
  return Date.now() - asked.at < LIFETIME_MS
}
