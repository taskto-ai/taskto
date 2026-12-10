import type { EntryRecord } from '@earendil-works/pi-durable'

export function excerptOf(entries: readonly EntryRecord[]): string {
  for (const entry of entries) {
    const message = entry.model?.find((m) => m.role === 'user')
    if (message?.role !== 'user') continue
    const data = entry.data && typeof entry.data === 'object' && !Array.isArray(entry.data) ? entry.data : undefined
    const content =
      typeof message.content === 'string'
        ? message.content
        : message.content
            .filter((part) => part.type === 'text')
            .map((part) => part.text)
            .join('')
    let text = entry.kind === 'taskto.input' && typeof data?.text === 'string' ? data.text : content
    if (entry.kind === 'taskto.input' && data?.files && typeof data.text !== 'string') {
      const header = "Attached files (in the user's knowledge base):"
      const at = text.indexOf(header)
      if (at >= 0) text = text.slice(0, at)
    }
    return Array.from(text.replace(/\s+/gu, ' ').trim()).slice(0, 80).join('')
  }
  return ''
}
