import type { AppDraft } from '../api'

type Raw = { label?: unknown; field?: unknown; value?: unknown }

function pathOf(value: unknown): string | undefined {
  const path = (value as { path?: unknown } | null | undefined)?.path
  return typeof path === 'string' ? path : undefined
}

export function draftFieldLabels(draft: AppDraft): Map<string, string> {
  const inputs = new Map<string, string>()
  const shown = new Map<string, string>()
  const components = [...(draft.components ?? []), ...(draft.screens ?? []).flatMap((s) => s.components ?? [])]
  for (const raw of components) {
    const c = raw as Raw | null
    if (!c || typeof c.label !== 'string' || c.label === '') continue
    const path = pathOf(c.value)
    if (typeof c.field === 'string' && !inputs.has(c.field)) inputs.set(c.field, c.label)
    if (path?.startsWith('/draft/')) {
      const name = path.slice('/draft/'.length)
      if (!inputs.has(name)) inputs.set(name, c.label)
    } else if (path?.startsWith('/record/') && !path.startsWith('/record/_')) {
      const name = path.slice('/record/'.length)
      if (!shown.has(name)) shown.set(name, c.label)
    }
  }
  for (const [name, label] of shown) if (!inputs.has(name)) inputs.set(name, label)
  return inputs
}
