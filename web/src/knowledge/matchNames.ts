import { fold } from '../palette/fold'

export function matchNames(filter: string): ((name: string) => boolean) | null {
  const query = fold(filter).trim()
  if (!query) return null
  const terms = query.split(/\s+/)
  return (name) => {
    const folded = fold(name)
    return terms.every((term) => folded.includes(term))
  }
}
