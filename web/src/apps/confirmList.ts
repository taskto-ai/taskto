export function confirmedBy(messages: unknown): string[] | undefined {
  if (!Array.isArray(messages)) return undefined
  let names: string[] | undefined
  for (const message of messages) {
    const update = (message as { updateDataModel?: { path?: unknown; value?: unknown } } | null)?.updateDataModel
    if (!update || (update.path !== '/' && update.path !== undefined)) continue
    if (update.value === null || typeof update.value !== 'object') continue
    const list = (update.value as Record<string, unknown>)._confirm
    names = Array.isArray(list) ? list.filter((name): name is string => typeof name === 'string') : []
  }
  return names
}
