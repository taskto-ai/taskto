import type { AppDraft } from '../api'

type Raw = { label?: unknown; field?: unknown; value?: unknown; action?: unknown }

function pathOf(value: unknown): string | undefined {
  const path = (value as { path?: unknown } | null | undefined)?.path
  return typeof path === 'string' ? path : undefined
}

function submittedKeys(components: Raw[]): Map<string, string[]> {
  const keys = new Map<string, string[]>()
  for (const c of components) {
    const context = (c.action as { event?: { context?: unknown } } | null | undefined)?.event?.context
    if (!context || typeof context !== 'object') continue
    for (const [key, value] of Object.entries(context)) {
      const path = pathOf(value)
      if (path === undefined) continue
      keys.set(path, [...(keys.get(path) ?? []), key])
    }
  }
  return keys
}

function firstLabel(into: Map<string, string>, name: string, label: string) {
  if (!into.has(name)) into.set(name, label)
}

function collect(components: Raw[], inputs: Map<string, string>, shown: Map<string, string>) {
  const submitted = submittedKeys(components)
  for (const c of components) {
    if (typeof c.label !== 'string' || c.label === '') continue
    const path = pathOf(c.value)
    if (path === undefined) continue
    if (typeof c.field === 'string') firstLabel(inputs, c.field, c.label)
    if (path.startsWith('/draft/')) {
      for (const name of submitted.get(path) ?? [path.slice('/draft/'.length)]) firstLabel(inputs, name, c.label)
    } else if (path.startsWith('/record/') && !path.startsWith('/record/_')) {
      firstLabel(shown, path.slice('/record/'.length), c.label)
    }
  }
}

export function draftFieldLabels(draft: AppDraft): Map<string, string> {
  const inputs = new Map<string, string>()
  const shown = new Map<string, string>()
  const groups = [draft.components ?? [], ...(draft.screens ?? []).map((s) => s.components ?? [])]
  for (const group of groups) {
    collect(
      (group as (Raw | null)[]).filter((c): c is Raw => !!c),
      inputs,
      shown,
    )
  }
  for (const [name, label] of shown) firstLabel(inputs, name, label)
  return inputs
}
