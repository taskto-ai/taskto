import type { StarterPackItem, StarterPackLocale } from '../api'
import { has, type Key, type T } from '../i18n'

export const PACK_LOCALES: readonly StarterPackLocale[] = ['en', 'pt-BR']

export const packLocale = (tag: string): StarterPackLocale => (tag.toLowerCase().startsWith('pt') ? 'pt-BR' : 'en')

const CLOSED = new Set(['applied', 'removed', 'name_in_use', 'skipped_exists'])

export const canChoose = (item: StarterPackItem) => !CLOSED.has(item.state)

export function choose(
  items: readonly StarterPackItem[],
  selected: ReadonlySet<string>,
  key: string,
  on: boolean,
): Set<string> {
  const byKey = new Map(items.map((item) => [item.key, item]))
  const next = new Set(selected)
  if (on) {
    const stack = [key]
    for (let current = stack.pop(); current !== undefined; current = stack.pop()) {
      const item = byKey.get(current)
      if (!item || !canChoose(item) || (next.has(current) && current !== key)) continue
      next.add(current)
      stack.push(...item.needs)
    }
    return next
  }
  next.delete(key)
  let changed = true
  while (changed) {
    changed = false
    for (const item of items) {
      if (next.has(item.key) && item.needs.some((need) => !next.has(need) && !alreadyThere(byKey.get(need)))) {
        next.delete(item.key)
        changed = true
      }
    }
  }
  return next
}

const alreadyThere = (item: StarterPackItem | undefined) => item === undefined || !canChoose(item)

export function reasonText(t: T, reason: string | undefined, code?: string): string {
  const named = [reason && `errors.starter_pack_${reason}`, code && `errors.${code}`].filter(
    (key): key is string => typeof key === 'string' && has(key),
  )
  return named[0] ? t(named[0] as Key) : t('settings.starterPacks.reasonUnknown')
}

const STATES = ['create', 'applied', 'removed', 'not_selected', 'name_in_use', 'skipped_exists', 'created', 'adopted']

export function stateText(t: T, state: string, reason?: string, code?: string): string {
  if (state === 'refused') return t('settings.starterPacks.state.refused', { reason: reasonText(t, reason, code) })
  if (STATES.includes(state)) return t(`settings.starterPacks.state.${state}` as Key)
  return t('settings.starterPacks.state.unknown')
}

export const stateTone = (state: string) => {
  if (state === 'create' || state === 'created' || state === 'adopted') return 'info' as const
  if (state === 'applied') return 'success' as const
  if (state === 'refused') return 'danger' as const
  return 'neutral' as const
}
