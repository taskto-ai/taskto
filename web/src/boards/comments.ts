import type { Comment } from '../api'

export function withComments(have: Comment[], read: Comment[]): Comment[] {
  const server = new Map(read.map((c) => [c.id, c]))
  let changed = false
  const merged = have.map((c) => {
    const fresh = server.get(c.id)
    if (!fresh || JSON.stringify(fresh) === JSON.stringify(c)) return c
    changed = true
    return fresh
  })
  const known = new Set(have.map((c) => c.id))
  const added = read.filter((c) => !known.has(c.id))
  return !changed && added.length === 0 ? have : [...merged, ...added].sort((a, b) => a.id - b.id)
}
