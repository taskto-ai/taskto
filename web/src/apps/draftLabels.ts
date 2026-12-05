import type { AppDraft } from '../api'

type Raw = { label?: unknown; field?: unknown; value?: unknown; action?: unknown }

function pathOf(value: unknown): string | undefined {
  const path = (value as { path?: unknown } | null | undefined)?.path
  return typeof path === 'string' ? path : undefined
}

function submittedKeys(components: Raw[]): Map<string, string[]> {
  const keys = new Map<string, string[]>()
  for (const c of components) {
    const context = (c?.action as { event?: { context?: unknown } } | null | undefined)?.event?.context
    if (!context || typeof context !== 'object') continue
    for (const [key, value] of Object.entries(context)) {
      const path = pathOf(value)
      if (path === undefined) continue
      keys.set(path, [...(keys.get(path) ?? []), key])
    }
  }
  return keys
}

export function draftFieldLabels(draft: AppDraft): Map<string, string> {
  const inputs = new Map<string, string>()
  const shown = new Map<string, string>()
  const components = (
    [...(draft.components ?? []), ...(draft.screens ?? []).flatMap((s) => s.components ?? [])] as (Raw | null)[]
  ).filter((c): c is Raw => !!c)
  const submitted = submittedKeys(components)
  const nameInputs = (path: string, label: string, root: string) => {
    for (const name of submitted.get(path) ?? [path.slice(root.length)]) {
      if (!inputs.has(name)) inputs.set(name, label)
    }
  }
  for (const c of components) {
    if (typeof c.label !== 'string' || c.label === '') continue
    const path = pathOf(c.value)
    if (typeof c.field === 'string' && !inputs.has(c.field)) inputs.set(c.field, c.label)
    if (path?.startsWith('/draft/')) {
      nameInputs(path, c.label, '/draft/')
    } else if (path?.startsWith('/record/') && !path.startsWith('/record/_')) {
      const name = path.slice('/record/'.length)
      if (!shown.has(name)) shown.set(name, c.label)
    }
  }
  for (const [name, label] of shown) if (!inputs.has(name)) inputs.set(name, label)
  return inputs
}
