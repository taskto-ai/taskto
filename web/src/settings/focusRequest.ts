const LIFETIME_MS = 30_000

let pending: { workspace: number; name: string; at: number } | null = null

export function requestSettingFocus(workspace: number, name: string) {
  pending = { workspace, name, at: Date.now() }
}

export function takeSettingFocus(workspace: number, name: string): boolean {
  const asked = pending
  if (!asked || asked.workspace !== workspace || asked.name !== name) return false
  pending = null
  return Date.now() - asked.at < LIFETIME_MS
}
