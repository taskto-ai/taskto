import type { AppDefinition } from '../api'

export function actionLabels(definition: AppDefinition | undefined): Map<string, string> {
  const labels = new Map<string, string>()
  const screens = definition?.screens?.map((screen) => screen.components ?? []) ?? [definition?.components ?? []]
  for (const components of screens) {
    const entries = components.filter((item): item is Record<string, unknown> => !!item && typeof item === 'object')
    const byId = new Map(entries.map((item) => [item.id, item]))
    for (const item of entries) {
      if (item.component !== 'Button' || typeof item.child !== 'string') continue
      const event = (item.action as { event?: { name?: unknown } } | undefined)?.event
      const child = byId.get(item.child)
      if (typeof event?.name !== 'string' || child?.component !== 'Text' || typeof child.text !== 'string') continue
      const label = child.text.trim()
      if (label && !labels.has(event.name)) labels.set(event.name, label)
    }
  }
  return labels
}
