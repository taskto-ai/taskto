import { holds, type Rule, type Values } from './rules'

let counter = 0

const CONTROLS = 'input, select, textarea'

export function linkLabels(root: ParentNode): void {
  for (const label of root.querySelectorAll('label')) {
    const parent = label.parentElement
    if (!parent) continue
    if (!label.id) label.id = `tt-label-${++counter}`
    const controls = [...parent.querySelectorAll<HTMLElement>(CONTROLS)].filter((c) => !c.closest('label'))
    for (const control of controls) {
      if (control.id && label.htmlFor === control.id) continue
      if (control.hasAttribute('aria-label') || control.hasAttribute('aria-labelledby')) continue
      if ((control as HTMLInputElement).labels?.length) continue
      control.setAttribute('aria-labelledby', label.id)
    }
    const group = parent.querySelector<HTMLElement>('.a2ui-choice-picker')
    if (group && !group.hasAttribute('aria-labelledby') && !group.hasAttribute('aria-label')) {
      group.setAttribute('role', 'group')
      group.setAttribute('aria-labelledby', label.id)
    }
  }
}

export function keepLabelsLinked(root: HTMLElement): () => void {
  linkLabels(root)
  const observer = new MutationObserver(() => linkLabels(root))
  observer.observe(root, { childList: true, subtree: true })
  return () => observer.disconnect()
}

function describedBy(el: HTMLElement, id: string): () => void {
  const before = el.getAttribute('aria-describedby')
  el.setAttribute('aria-describedby', before ? `${before} ${id}` : id)
  return () => {
    if (before === null) el.removeAttribute('aria-describedby')
    else el.setAttribute('aria-describedby', before)
  }
}

export function markInvalid(root: ParentNode, label: string, errorId: string): () => void {
  const named = [...root.querySelectorAll<HTMLElement>('label, legend')].filter(
    (el) => el.textContent?.trim() === label,
  )
  if (named.length !== 1) return () => {}
  const [only] = named
  const targets: HTMLElement[] = []
  if (only.tagName === 'LEGEND') {
    const group = only.closest('fieldset')
    if (group) targets.push(group)
  } else {
    const native = (only as HTMLLabelElement).control
    for (const control of root.querySelectorAll<HTMLElement>(CONTROLS)) {
      const linked = control.getAttribute('aria-labelledby')?.split(' ').includes(only.id) === true
      if (linked || control === native) targets.push(control)
    }
    for (const group of root.querySelectorAll<HTMLElement>('.a2ui-choice-picker')) {
      if (group.getAttribute('aria-labelledby')?.split(' ').includes(only.id)) targets.push(group)
    }
  }
  const undo: (() => void)[] = []
  for (const target of targets) {
    const restore = describedBy(target, errorId)
    if (target.tagName === 'FIELDSET' || target.classList.contains('a2ui-choice-picker')) {
      undo.push(restore)
      continue
    }
    const before = target.getAttribute('aria-invalid')
    target.setAttribute('aria-invalid', 'true')
    undo.push(() => {
      restore()
      if (before === null) target.removeAttribute('aria-invalid')
      else target.setAttribute('aria-invalid', before)
    })
  }
  return () => {
    for (const done of undo) done()
  }
}

export function fieldLabels(
  components: Iterable<[string, { type?: string; properties: Record<string, unknown> }]>,
  read: (path: string) => unknown,
): Map<string, string> {
  const byId = new Map(components)
  const seen = new Set<string>()
  const visible: { properties: Record<string, unknown> }[] = []
  const visit = (id: unknown) => {
    if (typeof id !== 'string' || seen.has(id)) return
    const c = byId.get(id)
    if (!c) return
    seen.add(id)
    visible.push(c)
    const p = c.properties
    if (c.type === 'Screens') {
      const current = typeof p.current === 'string' ? p.current : read(pathOf(p.current) ?? '')
      const shown = Array.isArray(p.screens)
        ? p.screens.find((s) => (s as { name?: unknown } | null)?.name === current)
        : undefined
      visit((shown as { child?: unknown } | undefined)?.child)
      return
    }
    if (c.type === 'Show') {
      const values = read(`/${p.source === 'record' ? 'record' : 'draft'}`)
      if (holds(p.when as Rule, (values ?? {}) as Values)) visit(p.child)
      return
    }
    visit(p.child)
    if (Array.isArray(p.children)) for (const child of p.children) visit(child)
    else visit((p.children as { componentId?: unknown } | undefined)?.componentId)
    if (Array.isArray(p.tabs)) for (const tab of p.tabs) visit((tab as { child?: unknown } | null)?.child)
    visit(p.trigger)
    visit(p.content)
  }
  if (byId.has('root')) visit('root')
  else for (const [id] of byId) visit(id)

  const byPath = new Map<string, string>()
  const labels = new Map<string, string>()
  for (const { properties: p } of visible) {
    if (typeof p.label !== 'string' || p.label === '') continue
    const path = pathOf(p.value)
    if (path !== undefined && !byPath.has(path)) byPath.set(path, p.label)
    if (typeof p.field === 'string' && !labels.has(p.field)) labels.set(p.field, p.label)
  }
  for (const { properties: p } of visible) {
    const context = ((p.action as { event?: { context?: unknown } } | undefined)?.event?.context ?? {}) as Record<
      string,
      unknown
    >
    for (const [name, bound] of Object.entries(context)) {
      const path = pathOf(bound)
      const label = path === undefined ? undefined : byPath.get(path)
      if (label && !labels.has(name)) labels.set(name, label)
    }
  }
  return labels
}

function pathOf(bound: unknown): string | undefined {
  const path = (bound as { path?: unknown } | null | undefined)?.path
  return typeof path === 'string' ? path : undefined
}
