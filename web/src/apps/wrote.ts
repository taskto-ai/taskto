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
