import type { ApitypesReleaseNote } from '../api.gen'

export function pickHighlights(note: ApitypesReleaseNote, locale: string): string {
  const texts = note.highlights ?? {}
  const language = locale.split('-')[0]
  const same = Object.keys(texts).find((tag) => tag.split('-')[0] === language)
  return texts[locale] ?? (same && texts[same]) ?? texts.en ?? ''
}
