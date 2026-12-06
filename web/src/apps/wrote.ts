export function wroteRecords(messages: unknown): boolean {
  if (!Array.isArray(messages)) return false
  return messages.some((message) => {
    const update = (message as { updateDataModel?: { path?: unknown; value?: unknown } } | null)?.updateDataModel
    if (!update) return false
    if (update.path === '/items') return true
    if (update.path !== '/' && update.path !== undefined) return false
    return typeof update.value === 'object' && update.value !== null && 'items' in update.value
  })
}

function record(items: unknown, id: number): string | undefined {
  if (!Array.isArray(items)) return undefined
  return JSON.stringify(items.find((i) => (i as { id?: unknown } | null)?.id === id))
}

export function recordsChanged(before: unknown, after: unknown, id: unknown): boolean {
  const n = Number(id)
  if (Number.isInteger(n) && n >= 1) return record(before, n) !== record(after, n)
  return JSON.stringify(before ?? null) !== JSON.stringify(after ?? null)
}
