export function matchesSkill(query: string, ...fields: string[]) {
  const text = fields.join(' ').toLowerCase()
  return query
    .trim()
    .toLowerCase()
    .split(/\s+/)
    .every((word) => text.includes(word))
}
