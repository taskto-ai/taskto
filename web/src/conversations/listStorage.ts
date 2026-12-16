import { readDraft, writeDraft } from '../uiState'

export const maxListEntries = 5000

export function saveListState(key: string | null, value: unknown) {
  if (key === null) return false
  const raw = value === null ? null : JSON.stringify(value)
  writeDraft(key, raw)
  return readDraft(key) === raw
}
