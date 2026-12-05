import type { AppDraft } from '../api'

type Raw = {
  component?: unknown
  label?: unknown
  field?: unknown
  value?: unknown
  action?: unknown
  items?: unknown
  columns?: unknown
}

const FIELD_INPUTS = new Set(['PhotoInput', 'LocationInput', 'SignatureInput', 'BarcodeInput', 'MarkdownInput'])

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

type Labels = {
  explicit: Map<string, string>
  fallback: Map<string, string>
  shown: Map<string, string>
  columns: Map<string, string>
}

function collectColumns(c: Raw, into: Labels) {
  if (c.component !== 'Table' || pathOf(c.items) !== '/items' || !Array.isArray(c.columns)) return
  for (const column of c.columns as ({ field?: unknown; label?: unknown } | null)[]) {
    if (typeof column?.field === 'string' && typeof column.label === 'string' && column.label !== '') {
      firstLabel(into.columns, column.field, column.label)
    }
  }
}

function collect(components: Raw[], into: Labels) {
  const submitted = submittedKeys(components)
  for (const c of components) {
    collectColumns(c, into)
    if (typeof c.label !== 'string' || c.label === '') continue
    if (typeof c.field === 'string' && typeof c.component === 'string' && FIELD_INPUTS.has(c.component)) {
      firstLabel(into.explicit, c.field, c.label)
    }
    const path = pathOf(c.value)
    if (path === undefined) continue
    if (path.startsWith('/draft/')) {
      const keys = submitted.get(path)
      if (keys) for (const name of keys) firstLabel(into.explicit, name, c.label)
      else firstLabel(into.fallback, path.slice('/draft/'.length), c.label)
    } else if (path.startsWith('/record/') && !path.startsWith('/record/_')) {
      firstLabel(into.shown, path.slice('/record/'.length), c.label)
    }
  }
}

export function draftFieldLabels(draft: Pick<AppDraft, 'components' | 'screens'>): Map<string, string> {
  const into: Labels = { explicit: new Map(), fallback: new Map(), shown: new Map(), columns: new Map() }
  const groups = [draft.components ?? [], ...(draft.screens ?? []).map((s) => s.components ?? [])]
  for (const group of groups) {
    collect(
      (group as (Raw | null)[]).filter((c): c is Raw => !!c),
      into,
    )
  }
  const labels = new Map(into.explicit)
  for (const rest of [into.fallback, into.shown, into.columns]) {
    for (const [name, label] of rest) firstLabel(labels, name, label)
  }
  return labels
}
